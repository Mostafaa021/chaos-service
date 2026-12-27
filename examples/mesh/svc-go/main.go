// svc-go is the Go implementation of the demo mesh service contract
// (examples/mesh/CONTRACT.md, design §32). It also runs the load generator.
// Behaviour comes from env vars:
//
//	SERVICE_NAME       name used in metrics (users, orders, ...)
//	MODE               service (default) | gateway | loadgen
//	DOWNSTREAMS        comma list of name@host:port + "!" (critical) or "?" (optional)
//	                   e.g. "payments@toxiproxy:20006!,notifications@toxiproxy:20008?"
//	CALL_PROBABILITY   chance to call each downstream per request (service mode), default 0.7
//	MAX_HOPS           stop calling further at this depth, default 5
//	UPSTREAM_TIMEOUT   per downstream call, default 800ms
//	WORK_MIN_MS/MAX_MS simulated own work, default 5..30
//	TARGET, RPS        loadgen mode: URL to hit and requests per second
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type downstream struct {
	name     string
	url      string
	critical bool
}

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "demo_http_requests_total", Help: "Requests served.",
	}, []string{"service", "code"})
	duration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "demo_http_request_duration_seconds", Help: "Request latency.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, .75, 1, 1.5, 2, 3, 5},
	}, []string{"service"})
	calls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "demo_downstream_calls_total", Help: "Calls to downstreams by outcome.",
	}, []string{"service", "downstream", "outcome"})
	info = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "demo_service_info", Help: "Which stack implements this service (always 1).",
	}, []string{"service", "stack", "runtime"})
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe localhost and exit (for Docker HEALTHCHECK)")
	flag.Parse()
	port := env("PORT", "8080")
	if *healthcheck {
		resp, err := http.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || resp.StatusCode != 200 {
			os.Exit(1)
		}
		os.Exit(0)
	}
	switch env("MODE", "service") {
	case "loadgen":
		loadgen()
	default:
		serve(port)
	}
}

func serve(port string) {
	s := &svc{
		name:     env("SERVICE_NAME", "svc"),
		gateway:  env("MODE", "service") == "gateway",
		prob:     envFloat("CALL_PROBABILITY", 0.7),
		maxHops:  envInt("MAX_HOPS", 5),
		workMin:  envInt("WORK_MIN_MS", 5),
		workMax:  envInt("WORK_MAX_MS", 30),
		timeout:  envDuration("UPSTREAM_TIMEOUT", 800*time.Millisecond),
		children: parseDownstreams(os.Getenv("DOWNSTREAMS")),
		client: &http.Client{Transport: &http.Transport{
			DisableKeepAlives: true, // new connection per call → Toxiproxy re-resolves DNS → spreads over replicas
			DialContext:       (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		}},
	}
	info.WithLabelValues(s.name, "go", runtime.Version()).Set(1)
	mux := http.NewServeMux()
	mux.HandleFunc("/work", s.work)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("/metrics", promhttp.Handler())
	log.Printf("%s listening on :%s, downstreams=%d gateway=%v", s.name, port, len(s.children), s.gateway)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}

type svc struct {
	name             string
	gateway          bool
	prob             float64
	maxHops          int
	workMin, workMax int
	timeout          time.Duration
	children         []downstream
	client           *http.Client
}

func (s *svc) work(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	hops, _ := strconv.Atoi(r.Header.Get("X-Hops"))
	code := http.StatusOK
	defer func() {
		requests.WithLabelValues(s.name, strconv.Itoa(code)).Inc()
		duration.WithLabelValues(s.name).Observe(time.Since(start).Seconds())
	}()

	// Own work.
	time.Sleep(time.Duration(s.workMin+rand.IntN(max(1, s.workMax-s.workMin+1))) * time.Millisecond)

	// Random route: which downstreams does this request touch?
	var chosen []downstream
	if hops < s.maxHops {
		if s.gateway && len(s.children) > 0 {
			k := 1 + rand.IntN(min(3, len(s.children)))
			for _, i := range rand.Perm(len(s.children))[:k] {
				chosen = append(chosen, s.children[i])
			}
		} else {
			for _, d := range s.children {
				if rand.Float64() < s.prob {
					chosen = append(chosen, d)
				}
			}
		}
	}

	// Call them in parallel; a failed critical call fails this request,
	// a failed optional call falls back.
	var wg sync.WaitGroup
	var mu sync.Mutex
	failedCritical := ""
	degraded := false
	for _, d := range chosen {
		wg.Add(1)
		go func(d downstream) {
			defer wg.Done()
			outcome := s.call(r.Context(), d, hops+1)
			if outcome == "ok" {
				calls.WithLabelValues(s.name, d.name, "ok").Inc()
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if d.critical {
				calls.WithLabelValues(s.name, d.name, outcome).Inc()
				failedCritical = d.name
			} else {
				calls.WithLabelValues(s.name, d.name, "fallback").Inc()
				degraded = true
			}
		}(d)
	}
	wg.Wait()

	if failedCritical != "" {
		code = http.StatusServiceUnavailable
		http.Error(w, s.name+": critical dependency "+failedCritical+" failed", code)
		return
	}
	if degraded {
		w.Header().Set("X-Degraded", "true")
	}
	fmt.Fprintf(w, "%s ok (hops=%d, called=%d, degraded=%v)\n", s.name, hops, len(chosen), degraded)
}

// call returns ok | error | timeout.
func (s *svc) call(parent context.Context, d downstream, hops int) string {
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	req.Header.Set("X-Hops", strconv.Itoa(hops))
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "timeout"
		}
		return "error"
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 500 {
		return "error"
	}
	return "ok"
}

func parseDownstreams(s string) []downstream {
	var out []downstream
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		critical := strings.HasSuffix(part, "!")
		part = strings.TrimRight(part, "!?")
		name, hostport, ok := strings.Cut(part, "@")
		if !ok {
			log.Fatalf("bad DOWNSTREAMS entry %q (want name@host:port! or ?)", part)
		}
		out = append(out, downstream{name: name, url: "http://" + hostport + "/work", critical: critical})
	}
	return out
}

func loadgen() {
	target := env("TARGET", "http://gateway:8080/work")
	rps := envInt("RPS", 30)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	go func() { // health endpoint so `docker compose up --wait` works for loadgen too
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
		log.Fatal(http.ListenAndServe(":"+env("PORT", "8080"), mux))
	}()
	log.Printf("loadgen: %d rps → %s", rps, target)
	tick := time.NewTicker(time.Second / time.Duration(rps))
	for range tick.C {
		go func() {
			resp, err := client.Get(target)
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return v
	}
	return def
}

func envDuration(k string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(k)); err == nil {
		return v
	}
	return def
}
