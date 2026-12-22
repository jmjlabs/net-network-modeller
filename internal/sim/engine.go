package sim

import (
	"bytes"
	"container/heap"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// LinkMetrics reports utilization, peak queue occupancy, and packet drops for a directed link.
type LinkMetrics struct {
	ID              string  `json:"id"`
	From            string  `json:"from"`
	To              string  `json:"to"`
	BandwidthMbps   float64 `json:"bandwidth_mbps"`
	TransmittedPkts int     `json:"transmitted_pkts"`
	QueueDrops      int     `json:"queue_drops"`
	ImpairmentDrops int     `json:"impairment_drops"`
	PeakQueuePkts   int     `json:"peak_queue_pkts"`
	QueueLimitPkts  int     `json:"queue_limit_pkts"`
	UtilizationPct  float64 `json:"utilization_pct"`
}

// FlowMetrics reports achieved goodput, packet loss, and end-to-end RTT percentiles for a traffic flow.
type FlowMetrics struct {
	ID            string   `json:"id"`
	Protocol      string   `json:"protocol"`
	Path          []string `json:"path"`
	SentPkts      int      `json:"sent_pkts"`
	DeliveredPkts int      `json:"delivered_pkts"`
	LostPkts      int      `json:"lost_pkts"`
	LossPct       float64  `json:"loss_pct"`
	GoodputMbps   float64  `json:"goodput_mbps"`
	MeanRTTMs     float64  `json:"mean_rtt_ms"`
	P95RTTMs      float64  `json:"p95_rtt_ms"`
	FinalCwnd     float64  `json:"final_cwnd,omitempty"`
}

// Report bundles complete discrete-event simulation results across links, flows, and fairness metrics.
type Report struct {
	ScenarioName     string        `json:"scenario_name"`
	DurationMs       float64       `json:"duration_ms"`
	EventsProcessed  int           `json:"events_processed"`
	JainsFairnessIdx float64       `json:"jains_fairness_index"`
	Flows            []FlowMetrics `json:"flows"`
	Links            []LinkMetrics `json:"links"`
	FormattedSummary string        `json:"formatted_summary"`
}

type eventKind int

const (
	evFlowTick eventKind = iota
	evHopArrive
	evFlowAck
	evFlowTimeout
)

type simEvent struct {
	timeMs float64
	seq    uint64
	kind   eventKind
	flowID int
	pktSeq int
	hopIdx int
	isAck  bool
}

type eventQueue []simEvent

func (q eventQueue) Len() int {
	return len(q)
}

func (q eventQueue) Less(i, j int) bool {
	if q[i].timeMs == q[j].timeMs {
		return q[i].seq < q[j].seq
	}
	return q[i].timeMs < q[j].timeMs
}

func (q eventQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
}

func (q *eventQueue) Push(x any) {
	*q = append(*q, x.(simEvent))
}

func (q *eventQueue) Pop() any {
	old := *q
	n := len(old)
	it := old[n-1]
	*q = old[:n-1]
	return it
}

type linkState struct {
	spec            *LinkSpec
	freeAtMs        float64
	transmittedPkts int
	transmittedBits float64
	queueDrops      int
	impairmentDrops int
	peakQueuePkts   int
}

type flowState struct {
	spec          FlowSpec
	fwdPath       []*LinkSpec
	revPath       []*LinkSpec
	pktBytes      int
	sentPkts      int
	deliveredPkts int
	lostPkts      int
	inflight      int
	cwnd          float64
	ssthresh      float64
	nextSeq       int
	sendTimes     map[int]float64
	acked         map[int]bool
	rtts          []float64
	baseRTTMs     float64
}

type prng struct {
	state uint64
}

func (r *prng) nextFloat64() float64 {
	r.state ^= r.state << 13
	r.state ^= r.state >> 7
	r.state ^= r.state << 17
	return float64(r.state&0x1fffffffffffff) / float64(1<<53)
}

// Run executes a discrete-event packet network simulation over Scenario and returns a Report.
func Run(sc Scenario) (*Report, error) {
	if sc.DurationMs <= 0 {
		sc.DurationMs = 1000
	}
	if sc.DurationMs > 20000 {
		sc.DurationMs = 20000
	}
	if len(sc.Flows) == 0 {
		return nil, errors.New("scenario requires at least one traffic flow")
	}

	graph, err := BuildGraph(sc)
	if err != nil {
		return nil, err
	}

	seed := sc.Seed
	if seed == 0 {
		seed = 0x2026cafe12345678
	}
	rng := &prng{state: seed}

	lStates := make(map[string]*linkState, len(graph.links))
	for id, ls := range graph.links {
		lStates[id] = &linkState{spec: ls}
	}

	fStates := make([]*flowState, len(sc.Flows))
	for i, fs := range sc.Flows {
		if fs.ID == "" {
			fs.ID = fmt.Sprintf("flow-%d", i+1)
		}
		if fs.Protocol == "" {
			fs.Protocol = ProtoTCPAIMD
		}
		pktBytes := fs.PacketBytes
		if pktBytes <= 0 {
			pktBytes = 1500
		}
		initCwnd := fs.InitialCwnd
		if initCwnd <= 0 {
			initCwnd = 10
		}
		fwd, pErr := graph.ShortestPath(fs.Source, fs.Destination)
		if pErr != nil {
			return nil, fmt.Errorf("flow %s forward route: %w", fs.ID, pErr)
		}
		var rev []*LinkSpec
		if fs.Protocol == ProtoTCPAIMD {
			rev, pErr = graph.ShortestPath(fs.Destination, fs.Source)
			if pErr != nil {
				// Synthesize symmetric ACK return delay if topology is strictly one-way
				rev = nil
			}
		}
		var baseRTT float64
		for _, hop := range fwd {
			baseRTT += hop.PropagationMs * 2.0
		}
		if baseRTT < 2.0 {
			baseRTT = 10.0
		}

		fStates[i] = &flowState{
			spec:      fs,
			fwdPath:   fwd,
			revPath:   rev,
			pktBytes:  pktBytes,
			cwnd:      float64(initCwnd),
			ssthresh:  32.0,
			sendTimes: make(map[int]float64),
			acked:     make(map[int]bool),
			baseRTTMs: baseRTT,
		}
	}

	eq := &eventQueue{}
	heap.Init(eq)
	var evSeq uint64

	pushEv := func(ev simEvent) {
		evSeq++
		ev.seq = evSeq
		heap.Push(eq, ev)
	}

	enqueuePacket := func(fIdx int, nowMs float64) {
		fs := fStates[fIdx]
		fs.nextSeq++
		pSeq := fs.nextSeq
		fs.sentPkts++
		fs.inflight++
		fs.sendTimes[pSeq] = nowMs

		pushEv(simEvent{
			timeMs: nowMs,
			kind:   evHopArrive,
			flowID: fIdx,
			pktSeq: pSeq,
			hopIdx: 0,
		})

		if fs.spec.Protocol == ProtoTCPAIMD {
			rtoMs := math.Max(fs.baseRTTMs*3.0, 60.0)
			pushEv(simEvent{
				timeMs: nowMs + rtoMs,
				kind:   evFlowTimeout,
				flowID: fIdx,
				pktSeq: pSeq,
			})
		}
	}

	fillTCPWindow := func(fIdx int, nowMs float64) {
		fs := fStates[fIdx]
		if nowMs >= sc.DurationMs {
			return
		}
		limit := int(math.Floor(fs.cwnd))
		if limit < 1 {
			limit = 1
		}
		for fs.inflight < limit {
			enqueuePacket(fIdx, nowMs)
		}
	}

	// Seed initial traffic events at t = 0
	for i, fs := range fStates {
		if fs.spec.Protocol == ProtoUDPCBR {
			pushEv(simEvent{timeMs: 0, kind: evFlowTick, flowID: i})
		} else {
			// Stagger TCP startup by 0.2ms * i so competing flows showcase realistic queue sharing
			fillTCPWindow(i, float64(i)*0.2)
		}
	}

	eventsProcessed := 0
	const maxEvents = 250000

	for eq.Len() > 0 && eventsProcessed < maxEvents {
		ev := heap.Pop(eq).(simEvent)
		if ev.timeMs > sc.DurationMs && ev.kind == evFlowTick {
			continue
		}
		eventsProcessed++
		fs := fStates[ev.flowID]

		switch ev.kind {
		case evFlowTick:
			if ev.timeMs >= sc.DurationMs {
				continue
			}
			enqueuePacket(ev.flowID, ev.timeMs)
			rateMbps := fs.spec.RateMbps
			if rateMbps <= 0 {
				rateMbps = 10.0
			}
			intervalMs := (float64(fs.pktBytes) * 8.0) / (rateMbps * 1000.0)
			if intervalMs < 0.05 {
				intervalMs = 0.05
			}
			pushEv(simEvent{
				timeMs: ev.timeMs + intervalMs,
				kind:   evFlowTick,
				flowID: ev.flowID,
			})

		case evHopArrive:
			path := fs.fwdPath
			pktSize := fs.pktBytes
			if ev.isAck {
				path = fs.revPath
				pktSize = 64
			}

			// Reached destination (or ACK returned to sender)!
			if ev.hopIdx >= len(path) {
				if !ev.isAck {
					fs.deliveredPkts++
					if fs.spec.Protocol == ProtoUDPCBR {
						fs.inflight--
						if sentAt, ok := fs.sendTimes[ev.pktSeq]; ok {
							fs.rtts = append(fs.rtts, (ev.timeMs-sentAt)*2.0)
							delete(fs.sendTimes, ev.pktSeq)
						}
					} else if len(fs.revPath) > 0 {
						pushEv(simEvent{
							timeMs: ev.timeMs,
							kind:   evHopArrive,
							flowID: ev.flowID,
							pktSeq: ev.pktSeq,
							hopIdx: 0,
							isAck:  true,
						})
					} else {
						// One-way graph fallback: return ACK after base one-way delay
						pushEv(simEvent{
							timeMs: ev.timeMs + (fs.baseRTTMs * 0.5),
							kind:   evFlowAck,
							flowID: ev.flowID,
							pktSeq: ev.pktSeq,
						})
					}
				} else {
					pushEv(simEvent{
						timeMs: ev.timeMs,
						kind:   evFlowAck,
						flowID: ev.flowID,
						pktSeq: ev.pktSeq,
					})
				}
				continue
			}

			hopSpec := path[ev.hopIdx]
			ls := lStates[hopSpec.ID]
			serialMs := (float64(pktSize) * 8.0) / (hopSpec.BandwidthMbps * 1000.0)

			// Virtual work-conserving FIFO queue depth at arrival instant ev.timeMs
			backlogMs := 0.0
			if ls.freeAtMs > ev.timeMs {
				backlogMs = ls.freeAtMs - ev.timeMs
			}
			queuedPkts := int(math.Ceil(backlogMs / serialMs))
			if queuedPkts > ls.peakQueuePkts {
				if queuedPkts > hopSpec.QueueLimitPkts {
					ls.peakQueuePkts = hopSpec.QueueLimitPkts
				} else {
					ls.peakQueuePkts = queuedPkts
				}
			}

			// Drop-Tail or RED Early Drop Check
			drop := false
			if queuedPkts >= hopSpec.QueueLimitPkts {
				drop = true
				ls.queueDrops++
			} else if strings.EqualFold(hopSpec.AQM, "red") && queuedPkts > hopSpec.QueueLimitPkts/2 {
				prob := float64(queuedPkts-(hopSpec.QueueLimitPkts/2)) / float64(hopSpec.QueueLimitPkts/2)
				if rng.nextFloat64() < (prob * 0.35) {
					drop = true
					ls.queueDrops++
				}
			}

			if !drop && hopSpec.LossRate > 0 && rng.nextFloat64() < hopSpec.LossRate {
				drop = true
				ls.impairmentDrops++
			}

			if drop {
				if !ev.isAck {
					fs.lostPkts++
					if fs.spec.Protocol == ProtoUDPCBR {
						fs.inflight--
						delete(fs.sendTimes, ev.pktSeq)
					}
				}
				continue
			}

			startTx := ev.timeMs
			if ls.freeAtMs > startTx {
				startTx = ls.freeAtMs
			}
			departMs := startTx + serialMs
			ls.freeAtMs = departMs
			ls.transmittedPkts++
			ls.transmittedBits += float64(pktSize) * 8.0

			jitter := 0.0
			if hopSpec.JitterMs > 0 {
				jitter = (rng.nextFloat64() - 0.5) * 2.0 * hopSpec.JitterMs
			}
			arriveNext := departMs + hopSpec.PropagationMs + jitter
			if arriveNext < departMs {
				arriveNext = departMs
			}

			pushEv(simEvent{
				timeMs: arriveNext,
				kind:   evHopArrive,
				flowID: ev.flowID,
				pktSeq: ev.pktSeq,
				hopIdx: ev.hopIdx + 1,
				isAck:  ev.isAck,
			})

		case evFlowAck:
			if fs.acked[ev.pktSeq] {
				continue
			}
			fs.acked[ev.pktSeq] = true
			if fs.inflight > 0 {
				fs.inflight--
			}
			if sentAt, ok := fs.sendTimes[ev.pktSeq]; ok {
				fs.rtts = append(fs.rtts, ev.timeMs-sentAt)
				delete(fs.sendTimes, ev.pktSeq)
			}
			// TCP Reno AIMD: Slow-start exponential growth below ssthresh, linear +1/cwnd congestion avoidance above
			if fs.cwnd < fs.ssthresh {
				fs.cwnd += 1.0
			} else {
				fs.cwnd += 1.0 / fs.cwnd
			}
			fillTCPWindow(ev.flowID, ev.timeMs)

		case evFlowTimeout:
			if fs.acked[ev.pktSeq] {
				continue
			}
			if _, pending := fs.sendTimes[ev.pktSeq]; !pending {
				continue
			}
			delete(fs.sendTimes, ev.pktSeq)
			if fs.inflight > 0 {
				fs.inflight--
			}
			// Multiplicative Decrease on packet drop detection
			fs.ssthresh = math.Max(fs.cwnd*0.5, 2.0)
			fs.cwnd = fs.ssthresh
			fillTCPWindow(ev.flowID, ev.timeMs)
		}
	}

	return summarizeSimulation(sc, fStates, lStates, eventsProcessed), nil
}

func summarizeSimulation(
	sc Scenario,
	fStates []*flowState,
	lStates map[string]*linkState,
	eventsProcessed int,
) *Report {
	durSec := sc.DurationMs / 1000.0
	flowOut := make([]FlowMetrics, len(fStates))
	var goodputs []float64

	for i, fs := range fStates {
		pathIDs := make([]string, 0, len(fs.fwdPath)+1)
		if len(fs.fwdPath) > 0 {
			pathIDs = append(pathIDs, fs.fwdPath[0].From)
			for _, h := range fs.fwdPath {
				pathIDs = append(pathIDs, h.To)
			}
		}
		goodput := (float64(fs.deliveredPkts*fs.pktBytes) * 8.0) / (durSec * 1_000_000.0)
		goodputs = append(goodputs, goodput)

		lossPct := 0.0
		if fs.sentPkts > 0 {
			lossPct = (float64(fs.lostPkts) / float64(fs.sentPkts)) * 100.0
		}
		meanRTT, p95RTT := rttStats(fs.rtts)

		flowOut[i] = FlowMetrics{
			ID:            fs.spec.ID,
			Protocol:      string(fs.spec.Protocol),
			Path:          pathIDs,
			SentPkts:      fs.sentPkts,
			DeliveredPkts: fs.deliveredPkts,
			LostPkts:      fs.lostPkts,
			LossPct:       round2(lossPct),
			GoodputMbps:   round3(goodput),
			MeanRTTMs:     round2(meanRTT),
			P95RTTMs:      round2(p95RTT),
			FinalCwnd:     round2(fs.cwnd),
		}
	}

	linkIDs := make([]string, 0, len(lStates))
	for id := range lStates {
		linkIDs = append(linkIDs, id)
	}
	sort.Strings(linkIDs)

	var linkOut []LinkMetrics
	for _, id := range linkIDs {
		ls := lStates[id]
		if strings.HasSuffix(id, ":rev") && ls.transmittedPkts == 0 {
			continue
		}
		capBits := ls.spec.BandwidthMbps * 1_000_000.0 * durSec
		util := 0.0
		if capBits > 0 {
			util = math.Min(100.0, (ls.transmittedBits/capBits)*100.0)
		}
		linkOut = append(linkOut, LinkMetrics{
			ID:              id,
			From:            ls.spec.From,
			To:              ls.spec.To,
			BandwidthMbps:   ls.spec.BandwidthMbps,
			TransmittedPkts: ls.transmittedPkts,
			QueueDrops:      ls.queueDrops,
			ImpairmentDrops: ls.impairmentDrops,
			PeakQueuePkts:   ls.peakQueuePkts,
			QueueLimitPkts:  ls.spec.QueueLimitPkts,
			UtilizationPct:  round2(util),
		})
	}

	fairness := jainsFairness(goodputs)
	rep := &Report{
		ScenarioName:     sc.Name,
		DurationMs:       sc.DurationMs,
		EventsProcessed:  eventsProcessed,
		JainsFairnessIdx: round3(fairness),
		Flows:            flowOut,
		Links:            linkOut,
	}
	rep.FormattedSummary = formatSimReport(rep)
	return rep
}

func formatSimReport(r *Report) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Scenario       : %s (%.0f ms | %d discrete events)\n", r.ScenarioName, r.DurationMs, r.EventsProcessed)
	fmt.Fprintf(&b, "Jain Fairness  : %.3f (1.000 = equal bandwidth sharing across flows)\n\n", r.JainsFairnessIdx)

	b.WriteString("Flow Performance:\n")
	for _, f := range r.Flows {
		fmt.Fprintf(&b, "  %-12s [%-8s] route=%s | goodput=%6.3f Mbps | sent=%4d deliv=%4d lost=%3d (%4.1f%%) | RTT mean=%6.2fms p95=%6.2fms\n",
			f.ID, f.Protocol, strings.Join(f.Path, "->"),
			f.GoodputMbps, f.SentPkts, f.DeliveredPkts, f.LostPkts, f.LossPct, f.MeanRTTMs, f.P95RTTMs)
	}

	b.WriteString("\nLink & Router Queue Telemetry:\n")
	for _, l := range r.Links {
		fmt.Fprintf(&b, "  %-16s (%s -> %s | %5.1f Mbps) util=%5.1f%% | tx=%4d pkts | peak_q=%3d/%3d | q_drops=%3d loss_drops=%3d\n",
			l.ID, l.From, l.To, l.BandwidthMbps, l.UtilizationPct,
			l.TransmittedPkts, l.PeakQueuePkts, l.QueueLimitPkts, l.QueueDrops, l.ImpairmentDrops)
	}
	return strings.TrimRight(b.String(), "\n")
}

func rttStats(vals []float64) (float64, float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	copied := make([]float64, len(vals))
	copy(copied, vals)
	sort.Float64s(copied)
	var sum float64
	for _, v := range copied {
		sum += v
	}
	idx95 := int(math.Ceil(0.95*float64(len(copied)))) - 1
	if idx95 < 0 {
		idx95 = 0
	}
	if idx95 >= len(copied) {
		idx95 = len(copied) - 1
	}
	return sum / float64(len(copied)), copied[idx95]
}

func jainsFairness(xs []float64) float64 {
	if len(xs) == 0 {
		return 1.0
	}
	var sum float64
	var sumSq float64
	for _, x := range xs {
		sum += x
		sumSq += x * x
	}
	if sumSq == 0 {
		return 0
	}
	return (sum * sum) / (float64(len(xs)) * sumSq)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}
