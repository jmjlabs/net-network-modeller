# net-network-modeller

Discrete-event packet network, router queueing, and congestion-control simulator in Go 1.27 modelling Dijkstra shortest-path forwarding, work-conserving FIFO link serialization, Drop-Tail vs. Random Early Detection (`RED`) active queue management, TCP Reno AIMD vs. UDP CBR dynamics, Jain's fairness index, and a Go WebAssembly laboratory.

## System Intention & Functional Specification

`net-network-modeller` evaluates packet-level queuing delay, bufferbloat, bottleneck utilization, and multi-flow bandwidth fairness across arbitrary JSON-defined or CLI-parameterized network topologies without requiring kernel virtual interfaces:

- **Priority-Queue Discrete-Event Engine:** Advances virtual simulation time across a min-heap of packet arrival, serialization departure, ACK return, CBR timer tick, and RTO loss-recovery events (`container/heap`) with deterministic 64-bit PRNG seeding.
- **Dijkstra Latency-Aware Topology Routing:** Validates directed or bidirectional point-to-point links (`BandwidthMbps`, `PropagationMs`, `JitterMs`, `LossRate`, `QueueLimitPkts`) and computes shortest paths weighted by propagation plus 1500-byte serialization cost.
- **Router Buffer Disciplines & Bufferbloat Analysis:** Models exact work-conserving link serialization schedules (`freeAtMs`), tracking instantaneous packet backlog watermarks under `droptail` vs. probabilistic early-drop `red` queues.
- **TCP Reno AIMD & UDP CBR Interaction:** Simulates exponential slow-start, linear congestion avoidance (`+1/cwnd`), multiplicative window halving on timeout drops, and Jain's fairness index $\mathcal{J}(x_1,\dots,x_n) = \frac{(\sum x_i)^2}{n \sum x_i^2}$ when responsive TCP flows compete against unresponsive UDP CBR streams.

## Architecture & Data Flow

```text
  JSON Scenario / CLI Parameters (-bandwidth-mbps -queue-pkts -aqm)
                               |
                               v
 +----------------------------------------------------------+
 |                   net-network-modeller                   |
 |                                                          |
 |  +----------------------+    +------------------------+  |
 |  | sim.BuildGraph &     |--->| Event Min-Heap (t_ms)  |  |
 |  | Dijkstra ShortestPath|    | - evFlowTick / HopArr  |  |
 |  +----------------------+    | - evFlowAck / Timeout  |  |
 |                              +-----------+------------+  |
 |                                          |               |
 |                                          v               |
 |                              +------------------------+  |
 |                              | Link Queue & TCP AIMD  |  |
 |                              | - Drop-Tail / RED AQM  |  |
 |                              | - SlowStart / Cwnd/2   |  |
 |                              | - Jain's Fairness Idx  |  |
 |                              +------------------------+  |
 +----------------------------------------------------------+
```

## Module Responsibilities

| Module / File | Responsibility |
| :--- | :--- |
| `cmd/net-network-modeller/main.go` | CLI flag parsing (`-scenario`, `-bandwidth-mbps`, `-latency-ms`, `-queue-pkts`, `-loss-pct`, `-aqm`, `-udp-cross-traffic`, `-json`, `-demo`). |
| `internal/sim/topology.go` | `Scenario`, `LinkSpec`, and `FlowSpec` schemas, bidirectional link expansion, and min-heap Dijkstra shortest-path solver. |
| `internal/sim/engine.go` | Discrete-event simulation loop, work-conserving link queue accounting, Drop-Tail/RED AQM, TCP AIMD state machine, and Jain's fairness report builder. |
| `internal/demo/demo.go` | Parameterized Dumbbell WAN bottleneck builder powering `make demo` comparative studies and the Go WASM playground. |
| `cmd/wasm-demo/main.go` | `GOOS=js GOARCH=wasm` bridge exporting interactive topology and AQM experiments to `web/`. |
| `internal/sim/engine_test.go` | Multi-hop Dijkstra route selection tests and quantitative Bufferbloat (`120`-pkt Drop-Tail) vs. `18`-pkt `RED` tail-RTT assertions. |

## Design Decisions & Trade-offs

- **Virtual Finish-Time Queue Accounting (`freeAtMs`):** Rather than allocating and shifting per-router linked lists of packet structs on every hop, each link tracks the exact millisecond `freeAtMs` when its serializer becomes idle. Arrival at $t$ sees backlog $\max(0, \text{freeAtMs} - t)$, giving $O(1)$ exact FIFO queueing delay and occupancy calculation per hop.
- **Deterministic Xorshift64 Seeding:** Using an explicit per-run 64-bit seed makes stochastic link loss and `RED` probabilistic drop experiments bit-for-bit reproducible across CI runs and browser sessions.
- **Tie-Breaking Event Sequence Numbers:** When multiple packet arrivals or ACKs occur at identical floating-point timestamps, ordering heap ties by monotonic insertion sequence preserves deterministic FIFO arrival ordering.

## Time & Space Complexity

*Note: Complexity reflects a graph of $V$ nodes and $E$ directed links processing $M$ discrete packet events across $F$ active flows.*

| Operation | Time Complexity | Space Complexity |
| :--- | :--- | :--- |
| Dijkstra Shortest-Path Setup (per flow) | $O((V + E) \log V)$ | $O(V + E)$ adjacency & distance maps |
| Discrete-Event Heap Step | $O(\log Q)$ for heap size $Q$ | $O(Q)$ active in-flight event queue |
| Full Simulation Run ($M$ events) | $O(M \log Q + F \cdot P \log P)$ (RTT sort) | $O(V + E + Q + F \cdot P)$ |

## Edge Cases Handled

- **Disconnected Graph Topologies:** Detects unreachable `(Source, Destination)` pairs during pre-run Dijkstra validation (`math.IsInf`) and returns a descriptive routing error before scheduling events.
- **One-Way Directed Topologies With TCP Flows:** Synthesizes symmetric return ACK propagation automatically when a custom JSON topology omits reverse physical edges and `Bidirectional` is `false`.
- **Negative Jitter Clamping:** Prevents negative uniform jitter draws from causing a packet to arrive at the next router earlier than its serialization departure timestamp (`arriveNext >= departMs`).
- **Runaway High-Rate CBR Guard:** Caps maximum discrete events (`250,000`) and simulation horizon (`20,000 ms`) so pathological sub-microsecond user inputs remain bounded in memory and CPU time.

## Usage & Verification Commands

```bash
# Run formatting check, static analysis, and race-detector test suite
make lint
make test

# Run self-contained local CLI bufferbloat, RED & UDP-vs-TCP study
make demo

# Build standalone binary and static GitHub Pages WASM playground (./dist)
make build
make build-pages

# Compare deep Drop-Tail bufferbloat against shallow RED queue discipline
./bin/net-network-modeller -bandwidth-mbps 10 -latency-ms 15 -queue-pkts 120 -aqm droptail
./bin/net-network-modeller -bandwidth-mbps 10 -latency-ms 15 -queue-pkts 20 -aqm red

# Run from a custom JSON topology scenario file
./bin/net-network-modeller -scenario ./topology.json -json
```

## Key Engineering Learnings

- **Why Deep Buffers Hurt Interactive Latency (Bufferbloat):** Loss-based TCP Reno expands `cwnd` until a queue drop occurs; increasing a `10 Mbps` bottleneck buffer from `20` to `120` packets (`1500 B` each) adds $\approx 120 \text{ ms}$ of standing queueing delay (`p95 RTT` jumps above `150 ms`) without increasing steady-state goodput.
- **Unresponsive Cross-Traffic Fairness Collapse:** Introducing a single `7.5 Mbps` unresponsive UDP CBR flow onto a `10 Mbps` Drop-Tail bottleneck forces responsive TCP AIMD flows to back off repeatedly on shared queue drops, driving Jain's fairness index sharply downward.
