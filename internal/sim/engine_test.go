package sim_test

import (
	"testing"

	"github.com/jmjlabs/net-network-modeller/internal/sim"
)

func TestDijkstraShortestPathRouting(t *testing.T) {
	sc := sim.Scenario{
		Bidirectional: true,
		Links: []sim.LinkSpec{
			{ID: "direct-slow", From: "A", To: "C", BandwidthMbps: 10, PropagationMs: 120},
			{ID: "fast-hop1", From: "A", To: "B", BandwidthMbps: 100, PropagationMs: 10},
			{ID: "fast-hop2", From: "B", To: "C", BandwidthMbps: 100, PropagationMs: 12},
		},
	}
	g, err := sim.BuildGraph(sc)
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}
	path, err := g.ShortestPath("A", "C")
	if err != nil {
		t.Fatalf("ShortestPath: %v", err)
	}
	if len(path) != 2 || path[0].ID != "fast-hop1" || path[1].ID != "fast-hop2" {
		t.Fatalf("expected 2-hop low-latency route A->B->C, got %+v", path)
	}
}

func TestBufferbloatVsREDQueueLatencyAndFairness(t *testing.T) {
	makeScenario := func(qLimit int, aqm string) sim.Scenario {
		return sim.Scenario{
			Name:          "dumbbell-bottleneck",
			DurationMs:    1500,
			Seed:          42,
			Bidirectional: true,
			Links: []sim.LinkSpec{
				{ID: "leaf-s1", From: "S1", To: "R1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
				{ID: "leaf-s2", From: "S2", To: "R1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
				{ID: "bottleneck", From: "R1", To: "R2", BandwidthMbps: 10, PropagationMs: 15, QueueLimitPkts: qLimit, AQM: aqm},
				{ID: "leaf-d1", From: "R2", To: "D1", BandwidthMbps: 100, PropagationMs: 2, QueueLimitPkts: 128},
			},
			Flows: []sim.FlowSpec{
				{ID: "tcp-1", Source: "S1", Destination: "D1", Protocol: sim.ProtoTCPAIMD},
				{ID: "tcp-2", Source: "S2", Destination: "D1", Protocol: sim.ProtoTCPAIMD},
			},
		}
	}

	bloated, err := sim.Run(makeScenario(120, "droptail"))
	if err != nil {
		t.Fatalf("Run bloated: %v", err)
	}
	shallowRED, err := sim.Run(makeScenario(18, "red"))
	if err != nil {
		t.Fatalf("Run shallow RED: %v", err)
	}

	if bloated.JainsFairnessIdx < 0.85 {
		t.Fatalf("expected high Jain fairness across symmetric TCP AIMD flows, got %.3f", bloated.JainsFairnessIdx)
	}
	// Deep 120-packet DropTail queue induces substantially higher p95 queueing RTT (bufferbloat) than 18-packet RED!
	if bloated.Flows[0].P95RTTMs <= shallowRED.Flows[0].P95RTTMs {
		t.Fatalf("expected bufferbloat p95 RTT (%.2fms) > shallow RED p95 RTT (%.2fms)",
			bloated.Flows[0].P95RTTMs, shallowRED.Flows[0].P95RTTMs)
	}
}
