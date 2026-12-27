package notify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type sender func(n Notice) error

func (f sender) Send(_ context.Context, _ string, n Notice) error { return f(n) }

func TestBackgroundNeverBlocksAndTriesThreeTimes(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	tries, hold := make(chan string, 10), make(chan bool)
	b := &Background{Retry: time.Millisecond, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sender: sender(func(n Notice) error {
		<-hold
		tries <- n.Title
		if n.Title == "bad" {
			return errors.New("no")
		}
		return nil
	})}
	b.Start(ctx)
	done := make(chan bool)
	go func() {
		b.Add(Notice{Title: "bad"})
		b.Add(Notice{Title: "good"})
		for range 200 { // more than the queue holds, while nothing gets through
			b.Add(Notice{Title: "more"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Add waits for the network")
	}
	close(hold)
	for i, want := range []string{"bad", "bad", "bad", "good", "more"} {
		if got := <-tries; got != want {
			t.Fatalf("send %d: %s, want %s", i, got, want)
		}
	}
}
