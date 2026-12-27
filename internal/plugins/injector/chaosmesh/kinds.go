package chaosmesh

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type lossParams struct {
	LossPercent int `yaml:"lossPercent"`
}

type delayParams struct {
	LatencyMs int `yaml:"latencyMs"`
	JitterMs  int `yaml:"jitterMs"`
}

type otherParams struct {
	OtherService string `yaml:"otherService"`
}

type cpuParams struct {
	// Pointers: an explicit 0 is refused, not replaced by the default.
	Workers     *int `yaml:"workers"`
	LoadPercent *int `yaml:"loadPercent"`
}

type memoryParams struct {
	SizeMB int `yaml:"sizeMB"`
}

func decode[T any](p map[string]any) (T, error) {
	var v T
	err := plugins.DecodeParams(p, &v)
	return v, err
}

func within(name string, v, lo, hi int) error {
	if v < lo || v > hi {
		return fmt.Errorf("%s must be %d..%d", name, lo, hi)
	}
	return nil
}

func number(name string, required bool, def, description string, lo, hi float64) plugins.ParamDoc {
	return plugins.ParamDoc{Name: name, Type: "int", Required: required, Default: def, Description: description, Min: plugins.Limit(lo), Max: plugins.Limit(hi)}
}

func or(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}

var kinds = []kind{
	{
		name: FaultNetworkLoss, resource: "networkchaos", object: "NetworkChaos",
		description: "Drops a share of the packets the chosen pods send. Calls get slow or time out.",
		params:      []plugins.ParamDoc{number("lossPercent", true, "", "Share of packets lost, in percent (1..100)", 1, 100)},
		spec: func(_ *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[lossParams](p)
			return map[string]any{"action": "loss", "loss": map[string]any{"loss": strconv.Itoa(v.LossPercent), "correlation": "0"}},
				errors.Join(err, within("lossPercent", v.LossPercent, 1, 100))
		},
	},
	{
		name: FaultNetworkDelay, resource: "networkchaos", object: "NetworkChaos",
		description: "Delays every packet the chosen pods send. A new connection waits twice: once to connect, once for the answer.",
		params: []plugins.ParamDoc{
			number("latencyMs", true, "", "Added delay in milliseconds (1..60000)", 1, 60000),
			number("jitterMs", false, "0", "Random +/- jitter in milliseconds, at most the latency", 0, 60000),
		},
		spec: func(_ *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[delayParams](p)
			err = errors.Join(err, within("latencyMs", v.LatencyMs, 1, 60000), within("jitterMs", v.JitterMs, 0, 60000))
			if v.JitterMs > v.LatencyMs {
				err = errors.Join(err, errors.New("jitterMs must be at most latencyMs"))
			}
			return map[string]any{"action": "delay", "delay": map[string]any{
				"latency": fmt.Sprintf("%dms", v.LatencyMs), "jitter": fmt.Sprintf("%dms", v.JitterMs), "correlation": "0"}}, err
		},
	},
	{
		name: FaultNetworkPartition, resource: "networkchaos", object: "NetworkChaos",
		description: "Cuts the chosen pods off from another service, both ways. Everyone else still reaches them.",
		params:      []plugins.ParamDoc{{Name: "otherService", Type: "service", Required: true, Description: "The service they can no longer talk to"}},
		spec: func(f *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[otherParams](p)
			if err != nil {
				return nil, err
			}
			s, err := f.service(v.OtherService)
			sel := map[string]any{}
			for k, l := range s.Selector {
				sel[k] = l
			}
			return map[string]any{"action": "partition", "direction": "both", "target": map[string]any{
				"mode": "all", "selector": map[string]any{"namespaces": []any{s.Namespace}, "labelSelectors": sel}}}, err
		},
	},
	{
		name: FaultDNSError, resource: "dnschaos", object: "DNSChaos", inContainer: true,
		description: "The chosen pods can't look up the name of another service, so they can't open new connections to it.",
		params:      []plugins.ParamDoc{{Name: "otherService", Type: "service", Required: true, Description: "The service whose name can't be found"}},
		spec: func(f *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[otherParams](p)
			if err != nil {
				return nil, err
			}
			s, err := f.service(v.OtherService)
			return map[string]any{"action": "error", "patterns": []any{s.Name, s.Name + ".*"}}, err
		},
	},
	{
		name: FaultCPUStress, resource: "stresschaos", object: "StressChaos", inContainer: true,
		description: "Keeps the processor busy inside the chosen pods.",
		params: []plugins.ParamDoc{
			number("workers", false, "1", "Busy processes per pod, each on one processor core (1..4)", 1, 4),
			number("loadPercent", false, "80", "How busy each one is, in percent (1..100)", 1, 100),
		},
		spec: func(_ *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[cpuParams](p)
			w, l := or(v.Workers, 1), or(v.LoadPercent, 80)
			return map[string]any{"stressors": map[string]any{"cpu": map[string]any{"workers": int64(w), "load": int64(l)}}},
				errors.Join(err, within("workers", w, 1, 4), within("loadPercent", l, 1, 100))
		},
	},
	{
		name: FaultMemoryStress, resource: "stresschaos", object: "StressChaos", inContainer: true,
		description: "Uses up memory inside the chosen pods. Only pods with a memory limit larger than this can be chosen.",
		params:      []plugins.ParamDoc{number("sizeMB", true, "", "Memory used per pod, in megabytes (1..4096)", 1, 4096)},
		spec: func(_ *Fault, p map[string]any) (map[string]any, error) {
			v, err := decode[memoryParams](p)
			return map[string]any{"stressors": map[string]any{"memory": map[string]any{"workers": int64(1), "size": fmt.Sprintf("%dMB", v.SizeMB)}}},
				errors.Join(err, within("sizeMB", v.SizeMB, 1, 4096))
		},
	},
}
