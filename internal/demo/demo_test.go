package demo

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNetworkModellerDemoEngine(t *testing.T) {
	eng := NewEngine()
	raw := eng.DispatchJSON(`{"bottleneck_mbps":10,"propagation_ms":15,"queue_limit_pkts":24,"aqm":"red","add_udp_burst_flow":true}`)
	var res Response
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if res.Report == nil || len(res.Report.Flows) != 3 {
		t.Fatalf("expected 3 simulated flows, got %+v", res.Report)
	}

	var buf bytes.Buffer
	if err := RunCLI(&buf); err != nil {
		t.Fatalf("RunCLI: %v", err)
	}
	if !strings.Contains(buf.String(), "Jain Fairness") {
		t.Fatalf("expected Jain Fairness metric in CLI walkthrough")
	}
}
