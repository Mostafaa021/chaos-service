// Package notify is the port for messages to people (design §21.1). A message is
// a hint to look into the app: losing one must never harm a run, and sending one
// must never hold up a request or a rollback.
package notify

import (
	"context"
	"log/slog"
	"time"
)

// Notice is one message. Its texts may come from users, so a Sender must show
// them as they are: no links, no formatting.
type Notice struct {
	Level Level
	Title string
	Text  string
	Facts []Fact
	Link  string // page of the app; "" = none
}

// Fact is one line, such as "Environment: mesh".
type Fact struct{ Name, Value string }

type Level int

const (
	Info    Level = iota // good to know
	Action               // somebody has to answer
	Problem              // something is, or was, broken
)

// Sender delivers a message to the channel of a team ("" = the common channel,
// also used for a team without a channel of its own). An error must not
// contain the address of the channel: whoever has it can post there.
type Sender interface {
	Send(ctx context.Context, team string, n Notice) error
}

// Background sends to the common channel without making the caller wait, for a
// program that has no store to remember its messages. It tries three times.
type Background struct {
	Sender Sender
	Log    *slog.Logger
	Retry  time.Duration // default 10s

	queue chan Notice
}

// Start sends until ctx ends.
func (b *Background) Start(ctx context.Context) {
	if b.Retry <= 0 {
		b.Retry = 10 * time.Second
	}
	b.queue = make(chan Notice, 100)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case n := <-b.queue:
				b.send(ctx, n)
			}
		}
	}()
}

func (b *Background) send(ctx context.Context, n Notice) {
	for try := 1; ; try++ {
		err := b.Sender.Send(ctx, "", n)
		if err == nil || ctx.Err() != nil {
			return
		}
		b.Log.Warn("message not sent", "title", n.Title, "try", try, "err", err)
		if try == 3 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(b.Retry):
		}
	}
}

// Add queues a message. When too many wait, it is dropped: it is in the log.
func (b *Background) Add(n Notice) {
	select {
	case b.queue <- n:
	default:
		b.Log.Warn("message not sent: too many are waiting", "title", n.Title)
	}
}
