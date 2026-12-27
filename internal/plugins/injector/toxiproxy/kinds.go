package toxiproxy

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// kind is one way to disturb a connection. All kinds have the proxy, the share of
// the connections and the direction in common, and differ in their numbers.
// What each one does to a caller was measured with the real Toxiproxy (design §8.2).
type kind struct {
	name        string // toxiproxy.NAME, and part of the name of its toxic
	toxic       string // what Toxiproxy calls it
	description string
	stream      string // the default direction: downstream = the answer, upstream = the request
	numbers     []number
	// check says what is wrong between two numbers that are fine by themselves.
	check func(v map[string]int) string
}

type number struct {
	param, description string
	required           bool // otherwise the default is min
	min, max           int
	attribute          string // of the toxic
	times              int    // the attribute is so many times the param; 0 = the same
}

var kinds = []kind{
	{
		name: "latency", toxic: "latency", stream: "downstream",
		description: "Adds latency (and jitter) to every connection through a Toxiproxy proxy.",
		numbers: []number{
			{param: "latencyMs", required: true, min: 1, max: 60000, attribute: "latency", description: "Added latency in milliseconds (1..60000)"},
			{param: "jitterMs", max: 60000, attribute: "jitter", description: "Random +/- jitter in milliseconds, at most the latency"},
		},
		check: func(v map[string]int) string {
			if v["jitterMs"] > v["latencyMs"] {
				return "jitterMs must be 0..latencyMs"
			}
			return ""
		},
	},
	{
		// Not the answer: a service that closes its connection after each answer
		// would end the waiting at once.
		name: "timeout", toxic: "timeout", stream: "upstream",
		description: "Loses every request on its way: the caller waits for an answer that never comes.",
		numbers: []number{
			{param: "closeAfterMs", max: 60000, attribute: "timeout", description: "Close the connection after so many milliseconds; 0 = not before the fault ends"},
		},
	},
	{
		name: "reset-peer", toxic: "reset_peer", stream: "downstream",
		description: "Cuts every connection (TCP reset), as a crashed service or a firewall does.",
		numbers: []number{
			{param: "afterMs", max: 60000, attribute: "timeout", description: "Cut it after so many milliseconds; 0 = at once"},
		},
	},
	{
		name: "bandwidth", toxic: "bandwidth", stream: "downstream",
		description: "Lets only so much data through per second, as a full line does.",
		numbers: []number{
			{param: "rateKBps", required: true, min: 1, max: 100000, attribute: "rate", description: "Kilobytes per second that still get through (1..100000)"},
		},
	},
	{
		name: "slicer", toxic: "slicer", stream: "downstream",
		description: "Sends the data in small pieces, with a pause after each one.",
		numbers: []number{
			{param: "pieceBytes", required: true, min: 1, max: 65536, attribute: "average_size", description: "Average size of a piece in bytes (1..65536)"},
			{param: "variationBytes", max: 65535, attribute: "size_variation", description: "Pieces are so many bytes larger or smaller, less than the size"},
			{param: "pauseMs", max: 1000, attribute: "delay", times: 1000, description: "Pause after each piece in milliseconds (0..1000)"},
		},
		check: func(v map[string]int) string {
			if v["variationBytes"] >= v["pieceBytes"] {
				return "variationBytes must be less than pieceBytes"
			}
			return ""
		},
	},
}

func (k kind) docs() []plugins.ParamDoc {
	out := []plugins.ParamDoc{{Name: "proxy", Type: "string", Required: true, Description: "Proxy name (must be opted in for the environment)"}}
	for _, n := range k.numbers {
		d := plugins.ParamDoc{Name: n.param, Type: "int", Required: n.required, Description: n.description,
			Min: plugins.Limit(float64(n.min)), Max: plugins.Limit(float64(n.max))}
		if !n.required {
			d.Default = strconv.Itoa(n.min)
		}
		out = append(out, d)
	}
	return append(out,
		plugins.ParamDoc{Name: "toxicity", Type: "float", Default: "1.0", Description: "Share of connections affected (0..1] — limits blast radius", Min: plugins.Limit(0), Max: plugins.Limit(1)},
		plugins.ParamDoc{Name: "stream", Type: "string", Default: k.stream, Description: "What is disturbed: downstream = the answers, upstream = the requests", Options: []string{"downstream", "upstream"}},
	)
}

// attributes checks the numbers and returns them as Toxiproxy wants them.
func (k kind) attributes(given map[string]float64) (out map[string]any, bad []string) {
	out = map[string]any{}
	v := map[string]int{}
	for name := range given {
		if !slices.ContainsFunc(k.numbers, func(n number) bool { return n.param == name }) {
			bad = append(bad, "unknown parameter "+name)
		}
	}
	slices.Sort(bad)
	for _, n := range k.numbers {
		g, ok := given[n.param]
		if !ok && !n.required {
			g = float64(n.min)
		}
		x := int(g)
		if x < n.min || x > n.max || float64(x) != g {
			bad = append(bad, fmt.Sprintf("%s must be a whole number, %d..%d", n.param, n.min, n.max))
		}
		v[n.param] = x
		out[n.attribute] = x * max(n.times, 1)
	}
	if k.check != nil && len(bad) == 0 {
		if why := k.check(v); why != "" {
			bad = append(bad, why)
		}
	}
	return out, bad
}
