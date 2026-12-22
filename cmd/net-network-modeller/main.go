package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/jmjlabs/net-network-modeller/internal/demo"
	"github.com/jmjlabs/net-network-modeller/internal/sim"
)

func main() {
	runDemo := flag.Bool("demo", false, "run self-contained bufferbloat, RED & AIMD queueing walkthrough and exit")
	scenarioFile := flag.String("scenario", "", "path to JSON topology & traffic scenario file")
	bottleneckMbps := flag.Float64("bandwidth-mbps", 10.0, "default Dumbbell bottleneck bandwidth in Mbps (when -scenario omitted)")
	propMs := flag.Float64("latency-ms", 15.0, "default Dumbbell bottleneck propagation delay in ms")
	queuePkts := flag.Int("queue-pkts", 32, "router FIFO buffer capacity in packets")
	lossPct := flag.Float64("loss-pct", 0.0, "random link packet impairment loss percentage (0..50)")
	aqm := flag.String("aqm", "droptail", "queue discipline: droptail or red")
	udpCross := flag.Bool("udp-cross-traffic", false, "inject unresponsive UDP CBR flow alongside competing TCP AIMD flows")
	jsonOut := flag.Bool("json", false, "emit simulation report as formatted JSON")
	flag.Parse()

	if *runDemo {
		if err := demo.RunCLI(os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}

	var rep *sim.Report
	if *scenarioFile != "" {
		raw, err := os.ReadFile(*scenarioFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "net-network-modeller: %v\n", err)
			os.Exit(1)
		}
		var sc sim.Scenario
		if err := json.Unmarshal(raw, &sc); err != nil {
			fmt.Fprintf(os.Stderr, "net-network-modeller: invalid scenario JSON: %v\n", err)
			os.Exit(2)
		}
		rep, err = sim.Run(sc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "net-network-modeller: %v\n", err)
			os.Exit(1)
		}
	} else {
		eng := demo.NewEngine()
		res := eng.Execute(demo.Request{
			BottleneckMbps:  *bottleneckMbps,
			PropagationMs:   *propMs,
			QueueLimitPkts:  *queuePkts,
			LossRatePct:     *lossPct,
			AQM:             *aqm,
			AddUDPBurstFlow: *udpCross,
		})
		if res.Error != "" {
			fmt.Fprintf(os.Stderr, "net-network-modeller: %s\n", res.Error)
			os.Exit(1)
		}
		rep = res.Report
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	fmt.Println(rep.FormattedSummary)
}
