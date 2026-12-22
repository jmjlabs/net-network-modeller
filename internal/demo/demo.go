package demo

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jmjlabs/net-network-modeller/internal/sim"
)

// Request configures an interactive discrete-event Dumbbell / Multi-Path network simulation.
type Request struct {
	Preset          string  `json:"preset"`
	BottleneckMbps  float64 `json:"bottleneck_mbps"`
	PropagationMs   float64 `json:"propagation_ms"`
	QueueLimitPkts  int     `json:"queue_limit_pkts"`
	LossRatePct     float64 `json:"loss_rate_pct"`
	AQM             string  `json:"aqm"`
	AddUDPBurstFlow bool    `json:"add_udp_burst_flow"`
}

// Response exposes the complete discrete-event simulation report.
type Response struct {
	Report *sim.Report `json:"report,omitempty"`
	Error  string      `json:"error,omitempty"`
}

// Engine executes sim.Run discrete-event packet simulations for CLI and WebAssembly playgrounds.
type Engine struct{}

// NewEngine creates an interactive discrete-event network modelling engine.
func NewEngine() *Engine {
	return &Engine{}
}

// DispatchJSON parses WebAssembly JSON commands.
func (e *Engine) DispatchJSON(raw string) string {
	var req Request
	_ = json.Unmarshal([]byte(raw), &req)
	res := e.Execute(req)
	out, _ := json.Marshal(res)
	return string(out)
}

// Execute builds a Dumbbell router topology from req parameters and runs the discrete-event engine.
func (e *Engine) Execute(req Request) Response {
	bw := req.BottleneckMbps
	if bw <= 0 {
		bw = 10.0
	}
	prop := req.PropagationMs
	if prop <= 0 {
		prop = 15.0
	}
	qLim := req.QueueLimitPkts
	if qLim <= 0 {
		qLim = 32
	}
	loss := req.LossRatePct / 100.0
	if loss < 0 {
		loss = 0
	}
	if loss > 0.5 {
		loss = 0.5
	}
	aqm := strings.ToLower(strings.TrimSpace(req.AQM))
	if aqm == "" {
		aqm = "droptail"
	}

	flows := []sim.FlowSpec{
		{ID: "tcp-flow-a", Source: "ClientA", Destination: "Origin", Protocol: sim.ProtoTCPAIMD},
		{ID: "tcp-flow-b", Source: "ClientB", Destination: "Origin", Protocol: sim.ProtoTCPAIMD},
	}
	if req.AddUDPBurstFlow {
		flows = append(flows, sim.FlowSpec{
			ID:          "udp-cbr-8m",
			Source:      "SensorUDP",
			Destination: "Origin",
			Protocol:    sim.ProtoUDPCBR,
			RateMbps:    bw * 0.75,
		})
	}

	name := req.Preset
	if name == "" {
		name = fmt.Sprintf("dumbbell-%.0fmbps-%s-q%d", bw, aqm, qLim)
	}

	sc := sim.Scenario{
		Name:          name,
		DurationMs:    1500,
		Seed:          20261222,
		Bidirectional: true,
		Links: []sim.LinkSpec{
			{ID: "access-a", From: "ClientA", To: "CoreR1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
			{ID: "access-b", From: "ClientB", To: "CoreR1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
			{ID: "access-udp", From: "SensorUDP", To: "CoreR1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
			{
				ID:             "wan-bottleneck",
				From:           "CoreR1",
				To:             "EdgeR2",
				BandwidthMbps:  bw,
				PropagationMs:  prop,
				JitterMs:       0.5,
				LossRate:       loss,
				QueueLimitPkts: qLim,
				AQM:            aqm,
			},
			{ID: "dc-uplink", From: "EdgeR2", To: "Origin", BandwidthMbps: 100, PropagationMs: 1, QueueLimitPkts: 128},
		},
		Flows: flows,
	}

	rep, err := sim.Run(sc)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{Report: rep}
}

// RunCLI runs a comparative study of Bufferbloat vs. RED Active Queue Management and UDP Cross-Traffic Starvation.
func RunCLI(w io.Writer) error {
	eng := NewEngine()
	_, _ = fmt.Fprintln(w, "=== net-network-modeller Discrete-Event Queueing, Bufferbloat & TCP AIMD Demonstration ===")

	r1 := eng.Execute(Request{
		Preset:         "1. Deep Drop-Tail Bufferbloat (10 Mbps WAN, 120-Packet Queue)",
		BottleneckMbps: 10,
		PropagationMs:  15,
		QueueLimitPkts: 120,
		AQM:            "droptail",
	})
	_, _ = fmt.Fprintf(w, "\n%s\n", r1.Report.FormattedSummary)

	r2 := eng.Execute(Request{
		Preset:         "2. Shallow RED Active Queue Management (10 Mbps WAN, 20-Packet Queue)",
		BottleneckMbps: 10,
		PropagationMs:  15,
		QueueLimitPkts: 20,
		AQM:            "red",
	})
	_, _ = fmt.Fprintf(w, "\n%s\n", r2.Report.FormattedSummary)

	r3 := eng.Execute(Request{
		Preset:          "3. Unresponsive UDP CBR Cross-Traffic Competing With TCP AIMD",
		BottleneckMbps:  10,
		PropagationMs:   15,
		QueueLimitPkts:  32,
		AQM:             "droptail",
		AddUDPBurstFlow: true,
	})
	_, _ = fmt.Fprintf(w, "\n%s\n", r3.Report.FormattedSummary)

	return nil
}
