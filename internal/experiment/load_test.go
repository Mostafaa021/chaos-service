package experiment

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func withLoad(load string) []byte {
	return []byte(`{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"x"},"spec":{"environment":"mesh","target":{"kind":"toxiproxy"},
	"fault":{"type":"toxiproxy.latency"},"duration":"60s","steadyState":[{"name":"e","query":"q","max":1}],"load":` + load + `}}`)
}

func TestTrafficPatternsAreAcceptedAndSurviveSaving(t *testing.T) {
	for _, load := range []string{
		`{"type":"k6","params":{"target":"gateway","pattern":"steady","rate":50}}`,
		`{"type":"k6","params":{"target":"gateway","pattern":"ramp","rate":50,"peak":100}}`,
		`{"type":"k6","params":{"target":"gateway","pattern":"spike","rate":50,"peak":100,"peakFor":"40s"}}`,
	} {
		e, err := Parse(withLoad(load))
		if err != nil {
			t.Fatalf("%s: %v", load, err)
		}
		b, err := json.Marshal(e) // what the server stores
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(b)
		if err != nil || *again.Spec.Load != *e.Spec.Load {
			t.Fatalf("%s: %v\n%+v\n%+v", load, err, e.Spec.Load, again.Spec.Load)
		}
	}
	e, err := Parse(withLoad(`{"type":"k6","params":{"target":"gateway","pattern":"spike","rate":50,"peak":100}}`))
	if err != nil || e.Spec.Load.Params.PeakFor.D() != 30*time.Second || e.Spec.Load.Params.Highest() != 100 {
		t.Fatalf("%v %+v", err, e)
	}
}

func TestTrafficMistakesAreNamed(t *testing.T) {
	for load, want := range map[string]string{
		`{"type":"jmeter","params":{"target":"g","pattern":"steady","rate":1}}`:                               "load.type must be k6",
		`{"type":"k6","params":{"pattern":"steady","rate":1}}`:                                                "target is required",
		`{"type":"k6","params":{"target":"g","pattern":"steady","rate":0}}`:                                   "at least 1 request",
		`{"type":"k6","params":{"target":"g","pattern":"steady","rate":-5}}`:                                  "at least 1 request",
		`{"type":"k6","params":{"target":"g","pattern":"wave","rate":1}}`:                                     "steady, ramp, spike or steps",
		`{"type":"k6","params":{"target":"g","pattern":"steady","rate":1,"peak":5}}`:                          "peak is only for",
		`{"type":"k6","params":{"target":"g","pattern":"ramp","rate":5,"peak":5}}`:                            "peak must be higher",
		`{"type":"k6","params":{"target":"g","pattern":"ramp","rate":5,"peak":9,"peakFor":"5s"}}`:             "peakFor is only for",
		`{"type":"k6","params":{"target":"g","pattern":"spike","rate":5,"peak":9,"peakFor":"41s"}}`:           "two thirds",
		`{"type":"k6","params":{"target":"g","pattern":"spike","rate":5,"peak":9,"peakFor":"100ms"}}`:         "at least 1s",
		`{"type":"k6","params":{"target":"g","pattern":"steady","rate":1,"script":"x.js"}}`:                   "script",
		`{"type":"k6","params":{"target":"g","pattern":"steady","rate":1,"url":"http://prod.example.com/x"}}`: "url",
	} {
		if _, err := Parse(withLoad(load)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", load, err, want)
		}
	}
}

// stepsDoc is a search for the traffic limit; more is added to the spec.
func stepsDoc(params, more string) []byte {
	return []byte(`{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"x"},"spec":{"environment":"mesh",
	"steadyState":[{"name":"e","query":"q","max":1}],"load":{"type":"k6","params":{"target":"gateway","pattern":"steps",` + params + `}}` + more + `}}`)
}

func TestStepsNeedNoFaultAndSurviveSaving(t *testing.T) {
	e, err := Parse(stepsDoc(`"rate":25,"step":25,"peak":200,"goal":100`, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !e.SearchesLimit() || e.FaultType() != "" || e.Spec.Load.Params.StepCount() != 8 || e.Spec.Duration.D() != 8*time.Minute || e.Spec.Load.Params.Highest() != 200 {
		t.Fatalf("%+v", e.Spec)
	}
	b, err := json.Marshal(e) // what the server stores: with the calculated duration and an empty target
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(b)
	if err != nil || *again.Spec.Load != *e.Spec.Load || again.Spec.Duration != e.Spec.Duration {
		t.Fatalf("%v\n%s", err, b)
	}
}

func TestMistakesInStepsAreNamed(t *testing.T) {
	const good = `"rate":25,"step":25,"peak":100`
	for _, tc := range []struct{ params, more, want string }{
		{`"rate":25,"peak":100`, "", "step must be at least 1"},
		{`"rate":25,"step":25,"peak":25`, "", "peak must be higher"},
		{`"rate":25,"step":25,"peak":110`, "", "must be one of the steps"},
		{`"rate":1,"step":1,"peak":21`, "", "21 steps are too many"},
		{`"rate":1,"step":1,"peak":9000000000000000000`, "", "too many"},
		{good + `,"stepFor":"39s"`, "", "stepFor must be between 40s"},
		{good + `,"stepFor":"2000000h"`, "", "stepFor must be between 40s"},
		{good + `,"goal":60`, "", "goal (60) must be one of the steps"},
		{good + `,"goal":125`, "", "goal (125) must be one of the steps"},
		{good + `,"goal":-25`, "", "goal (-25) must be one of the steps"},
		{good + `,"peakFor":"10s"`, "", "peakFor is only for"},
		{good, `,"fault":{"type":"toxiproxy.latency"}`, "spec.fault is not possible"},
		{good, `,"target":{"kind":"toxiproxy"}`, "belong to a fault"},
		{good, `,"blastRadius":{"value":50}`, "belong to a fault"},
		{good, `,"duration":"1m"`, "is calculated"},
		{good, `,"observation":{"interval":"20s"}`, "at most half"},
		{good, `,"abortWhen":[{"ref":"e","max":2,"for":"60s"}]`, "shorter than a step"},
	} {
		if _, err := Parse(stepsDoc(tc.params, tc.more)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s: %v; want %q", tc.params, tc.more, err, tc.want)
		}
	}
	slow := strings.Replace(string(stepsDoc(good, "")), `"max":1`, `"max":1,"for":"30s"`, 1)
	if _, err := Parse([]byte(slow)); err == nil || !strings.Contains(err.Error(), "shorter than the part of a step that counts (30s)") {
		t.Error(err)
	}
	if _, err := Parse(withLoad(`{"type":"k6","params":{"target":"g","pattern":"steady","rate":1,"goal":1}}`)); err == nil || !strings.Contains(err.Error(), "only for the pattern steps") {
		t.Error(err)
	}
}
