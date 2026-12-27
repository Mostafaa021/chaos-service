//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// teams stands in for the workflow of a Microsoft Teams channel. The stack of
// every suite gets its address, so that no test ever posts into the real channel
// of someone's .env file. Containers reach it as host.docker.internal, which
// needs Docker Desktop.
var teams standIn

type standIn struct {
	mu      sync.Mutex
	down    bool
	refused int
	got     []string // the readable text of each message
}

func (s *standIn) start(t *testing.T) (address string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return "http://host.docker.internal:" + port + "/workflows/e2e"
}

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		s.refused++
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	var m struct {
		Attachments []struct {
			ContentType string
			Content     struct {
				Type    string
				Body    []struct{ Inlines []struct{ Text string } }
				Actions []struct{ URL string }
			}
		}
	}
	if err := json.Unmarshal(b, &m); err != nil || len(m.Attachments) != 1 || m.Attachments[0].Content.Type != "AdaptiveCard" {
		w.WriteHeader(http.StatusBadRequest) // Teams would refuse it too
		return
	}
	var text []string
	for _, line := range m.Attachments[0].Content.Body {
		var parts []string
		for _, in := range line.Inlines {
			parts = append(parts, in.Text)
		}
		text = append(text, strings.Join(parts, ""))
	}
	for _, a := range m.Attachments[0].Content.Actions {
		text = append(text, a.URL)
	}
	s.got = append(s.got, strings.Join(text, "\n"))
	w.WriteHeader(http.StatusAccepted)
}

func (s *standIn) setDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down, s.refused = down, 0
}

func (s *standIn) refusedSome() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused > 0
}

// with returns the messages that contain all parts.
func (s *standIn) with(parts ...string) (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.got {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(m, p) }) {
			out = append(out, m)
		}
	}
	return out
}

// wait waits for the message that contains all parts, and wants it only once.
func (s *standIn) wait(t *testing.T, parts ...string) string {
	t.Helper()
	waitUntil(t, 90*time.Second, "a message with "+strings.Join(parts, " and "), func() bool { return len(s.with(parts...)) > 0 })
	if got := s.with(parts...); len(got) != 1 {
		t.Fatalf("%d messages with %v:\n%s", len(got), parts, strings.Join(got, "\n---\n"))
	}
	return s.with(parts...)[0]
}
