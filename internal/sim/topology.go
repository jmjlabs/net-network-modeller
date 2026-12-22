package sim

import (
	"container/heap"
	"errors"
	"math"
)

// LinkSpec defines a directed point-to-point network link with physical capacity, queue buffer, and loss rules.
type LinkSpec struct {
	ID             string  `json:"id"`
	From           string  `json:"from"`
	To             string  `json:"to"`
	BandwidthMbps  float64 `json:"bandwidth_mbps"`
	PropagationMs  float64 `json:"propagation_ms"`
	JitterMs       float64 `json:"jitter_ms"`
	LossRate       float64 `json:"loss_rate"`
	QueueLimitPkts int     `json:"queue_limit_pkts"`
	AQM            string  `json:"aqm,omitempty"`
}

// FlowProtocol selects Constant-Bit-Rate UDP or AIMD congestion-controlled TCP behavior.
type FlowProtocol string

// Supported flow transport models.
const (
	ProtoTCPAIMD FlowProtocol = "tcp-aimd"
	ProtoUDPCBR  FlowProtocol = "udp-cbr"
)

// FlowSpec defines a synthetic packet flow injected across the modelled network topology.
type FlowSpec struct {
	ID          string       `json:"id"`
	Source      string       `json:"source"`
	Destination string       `json:"destination"`
	Protocol    FlowProtocol `json:"protocol"`
	RateMbps    float64      `json:"rate_mbps,omitempty"`
	PacketBytes int          `json:"packet_bytes,omitempty"`
	InitialCwnd int          `json:"initial_cwnd,omitempty"`
}

// Scenario bundles a network graph, traffic flows, and discrete-event simulation horizon.
type Scenario struct {
	Name          string     `json:"name"`
	DurationMs    float64    `json:"duration_ms"`
	Seed          uint64     `json:"seed"`
	Bidirectional bool       `json:"bidirectional"`
	Links         []LinkSpec `json:"links"`
	Flows         []FlowSpec `json:"flows"`
}

// Graph stores validated nodes, directed links, and shortest-path forwarding tables.
type Graph struct {
	nodes map[string]bool
	adj   map[string][]*LinkSpec
	links map[string]*LinkSpec
}

// BuildGraph validates Scenario links and optionally mirrors reverse links when Bidirectional is true.
func BuildGraph(sc Scenario) (*Graph, error) {
	if len(sc.Links) == 0 {
		return nil, errors.New("topology requires at least one link")
	}
	g := &Graph{
		nodes: make(map[string]bool),
		adj:   make(map[string][]*LinkSpec),
		links: make(map[string]*LinkSpec),
	}

	addLink := func(ls LinkSpec) error {
		if ls.ID == "" || ls.From == "" || ls.To == "" {
			return errors.New("link requires non-empty id, from, and to fields")
		}
		if ls.BandwidthMbps <= 0 {
			return errors.New("link bandwidth_mbps must be positive: " + ls.ID)
		}
		if ls.PropagationMs < 0 {
			return errors.New("link propagation_ms cannot be negative: " + ls.ID)
		}
		if ls.LossRate < 0 || ls.LossRate > 1 {
			return errors.New("link loss_rate must be within [0, 1]: " + ls.ID)
		}
		if ls.QueueLimitPkts <= 0 {
			ls.QueueLimitPkts = 64
		}
		if _, dup := g.links[ls.ID]; dup {
			return errors.New("duplicate link id: " + ls.ID)
		}
		copied := ls
		g.nodes[ls.From] = true
		g.nodes[ls.To] = true
		g.adj[ls.From] = append(g.adj[ls.From], &copied)
		g.links[ls.ID] = &copied
		return nil
	}

	for _, l := range sc.Links {
		if err := addLink(l); err != nil {
			return nil, err
		}
		if sc.Bidirectional {
			revID := l.ID + ":rev"
			if _, exists := g.links[revID]; !exists {
				rev := l
				rev.ID = revID
				rev.From = l.To
				rev.To = l.From
				if err := addLink(rev); err != nil {
					return nil, err
				}
			}
		}
	}
	return g, nil
}

// ShortestPath computes the minimum-latency path of LinkSpecs from src to dst using Dijkstra's algorithm.
func (g *Graph) ShortestPath(src, dst string) ([]*LinkSpec, error) {
	if !g.nodes[src] || !g.nodes[dst] {
		return nil, errors.New("unknown source or destination node in topology")
	}
	if src == dst {
		return nil, errors.New("flow source and destination must differ")
	}

	dist := make(map[string]float64, len(g.nodes))
	prevEdge := make(map[string]*LinkSpec, len(g.nodes))
	for n := range g.nodes {
		dist[n] = math.Inf(1)
	}
	dist[src] = 0

	pq := &dijkstraHeap{{node: src, cost: 0}}
	heap.Init(pq)

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(dijkstraItem)
		if cur.cost > dist[cur.node] {
			continue
		}
		if cur.node == dst {
			break
		}
		for _, edge := range g.adj[cur.node] {
			// Weight combines base propagation latency + 1500-byte serialization delay
			serialMs := (1500.0 * 8.0) / (edge.BandwidthMbps * 1000.0)
			weight := edge.PropagationMs + serialMs
			if weight <= 0 {
				weight = 0.001
			}
			nextCost := cur.cost + weight
			if nextCost < dist[edge.To] {
				dist[edge.To] = nextCost
				prevEdge[edge.To] = edge
				heap.Push(pq, dijkstraItem{node: edge.To, cost: nextCost})
			}
		}
	}

	if math.IsInf(dist[dst], 1) {
		return nil, errors.New("no route between " + src + " and " + dst)
	}

	var rev []*LinkSpec
	at := dst
	for at != src {
		e := prevEdge[at]
		rev = append(rev, e)
		at = e.From
	}
	path := make([]*LinkSpec, len(rev))
	for i := range rev {
		path[i] = rev[len(rev)-1-i]
	}
	return path, nil
}

type dijkstraItem struct {
	node string
	cost float64
}

type dijkstraHeap []dijkstraItem

func (h dijkstraHeap) Len() int {
	return len(h)
}

func (h dijkstraHeap) Less(i, j int) bool {
	return h[i].cost < h[j].cost
}

func (h dijkstraHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
}

func (h *dijkstraHeap) Push(x any) {
	*h = append(*h, x.(dijkstraItem))
}

func (h *dijkstraHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}
