package experiment

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const valid = `
apiVersion: chaos/v1
kind: Experiment
metadata: { name: payments-latency, team: payments }
spec:
  environment: local
  target: { kind: toxiproxy }
  fault:
    type: toxiproxy.latency
    params: { proxy: payments, latencyMs: 500 }
  duration: 1m
  steadyState:
    - name: error-rate
      query: sum(rate(x[1m]))
      max: 0.01
  abortWhen:
    - { ref: error-rate, max: 0.1, for: 15s }
`

func TestParseValidAppliesDefaults(t *testing.T) {
	e, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if e.Spec.Duration.D() != time.Minute || e.Spec.AbortWhen[0].For.D() != 15*time.Second {
		t.Fatalf("durations not parsed: %+v", e.Spec)
	}
	if e.Spec.Observation.Interval.D() != DefaultObservationInterval || e.Spec.Recovery.Within.D() != DefaultRecoveryWithin {
		t.Fatal("defaults not applied")
	}
	if len(e.Version) != 12 {
		t.Fatalf("version = %q", e.Version)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	// A typo must never silently disable a threshold.
	_, err := Parse([]byte(strings.Replace(valid, "max: 0.01", "maxx: 0.01", 1)))
	if err == nil || !strings.Contains(err.Error(), "maxx") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
}

func TestValidationListsAllProblems(t *testing.T) {
	_, err := Parse([]byte(`
apiVersion: chaos/v1
kind: Experiment
metadata: { name: x }
spec:
  environment: local
  target: { kind: kubernetes }
  fault: { type: kubernetes.pod-kill }
  duration: 0s
  load: { type: k6 }
  blastRadius: { mode: percent, value: 150 }
  steadyState:
    - { name: a, query: q }
  abortWhen:
    - { ref: missing, max: 1 }
`))
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	for _, want := range []string{"namespace", "selector", "duration", "load", "1..100", "min or max", "missing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing problem about %q in:\n%v", want, err)
		}
	}
}

func TestChecks(t *testing.T) {
	max := 0.01
	c := Check{Max: &max}
	if !c.Within(0.01) || c.Within(0.02) {
		t.Fatal("Within wrong")
	}
	a := AbortRule{Max: &max}
	if a.Breached(0.01) || !a.Breached(0.02) {
		t.Fatal("Breached wrong")
	}
}

func TestCheckForMustBeShorterThanDuration(t *testing.T) {
	y := `apiVersion: chaos/v1
kind: Experiment
metadata: {name: x}
spec:
  environment: e
  target: {kind: toxiproxy}
  fault: {type: toxiproxy.latency}
  duration: 30s
  steadyState:
    - {name: err, query: q, max: 0.05, for: 30s}
`
	if _, err := Parse([]byte(y)); err == nil || !strings.Contains(err.Error(), "shorter than spec.duration") {
		t.Fatalf("for >= duration must be rejected, got %v", err)
	}
	ok := strings.Replace(y, "for: 30s", "for: 10s", 1)
	e, err := Parse([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if e.Spec.SteadyState[0].For.D().Seconds() != 10 {
		t.Fatal("for not parsed")
	}
}

// Review findings: an interval longer than the heartbeat allows, an abort rule
// that could never fire, and a negative recovery window are all refused.
func TestTimingLimits(t *testing.T) {
	base := `apiVersion: chaos/v1
kind: Experiment
metadata: {name: x}
spec:
  environment: e
  target: {kind: toxiproxy}
  fault: {type: toxiproxy.latency}
  duration: 5m
  steadyState:
    - {name: err, query: q, max: 0.05}
  abortWhen:
    - {ref: err, max: 0.5, for: 10s}
  observation: {interval: 30s}
  recovery: {within: 1m}
`
	if _, err := Parse([]byte(base)); err != nil {
		t.Fatalf("valid limits rejected: %v", err)
	}
	for bad, want := range map[[2]string]string{
		{"interval: 30s", "interval: 45s"}: "observation.interval must be at most 30s",
		{"for: 10s", "for: 5m"}:            "rule could never fire",
		{"within: 1m", "within: -30s"}:     "recovery.within must be >= 0",
	} {
		_, err := Parse([]byte(strings.Replace(base, bad[0], bad[1], 1)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", bad[1], err, want)
		}
	}
}

// The API stores and returns experiments as JSON and parses them with the
// same strict parser, so a round trip must lose nothing and typos must fail.
func TestJSONRoundTrip(t *testing.T) {
	src := `{"apiVersion":"chaos/v1","kind":"Experiment","metadata":{"name":"j"},"spec":{
	 "environment":"mesh","target":{"kind":"toxiproxy"},"duration":"1m30s",
	 "fault":{"type":"toxiproxy.latency","params":{"proxy":"payments","latencyMs":2000,"toxicity":0.5}},
	 "steadyState":[{"name":"e","query":"up","max":0,"for":"10s"}],
	 "abortWhen":[{"ref":"e","max":0.05,"for":"10s"}]}}`
	a, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	a.Version, c.Version = "", ""
	if !reflect.DeepEqual(a, c) {
		t.Fatalf("round trip changed the experiment:\n%+v\n%+v", a, c)
	}
	if _, err := Parse([]byte(strings.Replace(src, `"max":0,`, `"maxx":0,`, 1))); err == nil {
		t.Fatal("a typo in a JSON field must be refused")
	}
}

// JSON libraries differ in how they write strings; all of it is valid JSON and
// must be read, also after the experiment was stored and is read again.
func TestEveryJSONStringFormIsRead(t *testing.T) {
	src := `{"apiVersion":"chaos\/v1","kind":"Experiment","metadata":{"name":"\ud83d\ude00 \u007f \"q\" \\ \u00e9","team":"é😀"},"spec":{
	 "environment":"mesh","target":{"kind":"toxiproxy"},"duration":"1m","fault":{"type":"toxiproxy.latency"},
	 "steadyState":[{"name":"e","query":"a{b=~\"5..\"} < 1","max":0}]}}`
	for range 2 {
		e, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if e.Metadata.Name != "😀 \x7f \"q\" \\ é" || e.Metadata.Team != "é😀" || e.Spec.SteadyState[0].Query != `a{b=~"5.."} < 1` {
			t.Fatalf("%+v", e)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		src = string(b)
	}
	if _, err := Parse([]byte(strings.Replace(src, `"max":0`, `"max":0,"max":1`, 1))); err == nil {
		t.Fatal("a limit given twice must be refused, not guessed")
	}
}

func TestNamesAndLimitsAStoreCannotKeepAreRefused(t *testing.T) {
	long := strings.Repeat("n", 257)
	for name, src := range map[string]string{
		"name":       strings.Replace(valid, "name: payments-latency", "name: "+long, 1),
		"team":       strings.Replace(valid, "team: payments", "team: "+long, 1),
		"wide name":  strings.Replace(valid, "name: payments-latency", "name: "+strings.Repeat("😀", 129), 1),
		"infinite":   strings.Replace(valid, "max: 0.01", "max: .inf", 1),
		"no number":  strings.Replace(valid, "max: 0.01", "max: .nan", 1),
		"abort rule": strings.Replace(valid, "max: 0.1,", "max: -.inf,", 1),
	} {
		var invalid *ValidationError
		if _, err := Parse([]byte(src)); !errors.As(err, &invalid) || len(invalid.Problems) != 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse([]byte(strings.Replace(valid, "name: payments-latency", "name: "+long[:256], 1))); err != nil {
		t.Error(err)
	}
}
