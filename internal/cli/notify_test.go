package cli

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// teamsChannel adds a stand-in for a Teams channel to the config of g.
func teamsChannel(t *testing.T, g *globalFlags, status int) <-chan string {
	t.Helper()
	got := make(chan string, 10)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	f, err := os.OpenFile(g.config, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("notify: { msteams: { webhookEnv: TEST_TEAMS, teams: { Shop: TEST_TEAMS_SHOP } } }\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_TEAMS", s.URL+"/x?sig=top-secret")
	return got
}

func notifyTest(g *globalFlags, args ...string) (string, error) {
	cmd := newNotifyCmd(g)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(append([]string{"test"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestNotifyTestSaysWhetherAMessageArrives(t *testing.T) {
	g := testConfig(t, "test-shared")
	if _, err := notifyTest(g); err == nil || !strings.Contains(err.Error(), "nothing sent") {
		t.Fatalf("without a notify part: %v", err)
	}
	got := teamsChannel(t, g, 202)
	for team, want := range map[string]string{"Shop": "common channel", "Shpo": "common channel", "shop": "channel of team Shop"} {
		if team == "shop" { // now it has a channel of its own
			t.Setenv("TEST_TEAMS_SHOP", os.Getenv("TEST_TEAMS"))
		} else {
			t.Setenv("TEST_TEAMS_SHOP", "")
		}
		out, err := notifyTest(g, "--team", team)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%s: %q %v", team, out, err)
		}
		if m := <-got; !strings.Contains(m, "Test message from Chaos") {
			t.Fatal(m)
		}
	}
	t.Setenv("TEST_TEAMS", "")
	if _, err := notifyTest(g); err == nil {
		t.Fatal("an empty variable means no messages, and the test must say so")
	}

	g = testConfig(t, "test-shared")
	teamsChannel(t, g, 403)
	if _, err := notifyTest(g); err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestTheServerSendsMessages(t *testing.T) {
	g := testConfig(t, "test-shared")
	got := teamsChannel(t, g, 202)
	t.Setenv("TEST_AGENT_TOKEN", strings.Repeat("t", 32))
	if _, err := testStore.ActivateKillSwitch(context.Background(), "kim", "wrong database"); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, g, l, "http://"+l.Addr().String(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	select {
	case m := <-got:
		if !strings.Contains(m, "Everything was stopped") || !strings.Contains(m, "wrong database") {
			t.Fatal(m)
		}
	case err := <-done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("no message")
	}
	stop()
	<-done

	t.Setenv("TEST_TEAMS", "top-secret") // not an address
	l, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := serve(context.Background(), g, l, "", slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("a wrong address must stop the start, without showing it: %v", err)
	}
}
