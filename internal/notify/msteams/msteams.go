// Package msteams sends messages to Microsoft Teams channels: an Adaptive Card,
// posted to the address of a Teams workflow (template "Send webhook alerts to a
// channel").
package msteams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/notify"
)

const (
	timeout = 10 * time.Second
	maxText = 500 // characters of one value; Teams refuses more than 28 KB in all
)

// Sender knows the address of each channel.
type Sender struct {
	common string
	teams  map[string]string // by lower-case name
	http   *http.Client
}

// New returns a sender. teams may leave out any team: its messages go to common.
func New(common string, teams map[string]string) (*Sender, error) {
	s := &Sender{common: common, teams: map[string]string{}, http: &http.Client{
		Timeout: timeout,
		// A redirect would take the message to an address nobody configured.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	check := func(what, address string) error {
		if u, err := url.Parse(address); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			return fmt.Errorf("the Teams address of %s must be https://…", what) // never show it
		}
		return nil
	}
	if err := check("the common channel", common); err != nil {
		return nil, err
	}
	for team, address := range teams {
		if err := check("team "+team, address); err != nil {
			return nil, err
		}
		s.teams[strings.ToLower(team)] = address
	}
	return s, nil
}

func (s *Sender) Send(ctx context.Context, team string, n notify.Notice) error {
	address, ok := s.teams[strings.ToLower(team)]
	if !ok {
		address = s.common
	}
	body, err := json.Marshal(message(n))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("the Teams address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.http.Do(req)
	if err != nil {
		var u *url.Error // its text contains the address
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("Teams can't be reached: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("Teams answered %s", res.Status)
	}
	return nil
}

type object = map[string]any

// message builds the card. Teams reads Markdown in text blocks and facts, so
// everything goes into text runs: a name must not become a link.
func message(n notify.Notice) object {
	color := map[notify.Level]string{notify.Info: "good", notify.Action: "warning", notify.Problem: "attention"}[n.Level]
	line := func(runs ...object) object { return object{"type": "RichTextBlock", "inlines": runs} }
	run := func(text string) object { return object{"type": "TextRun", "text": short(text)} }

	title := run(n.Title)
	title["weight"], title["size"], title["color"] = "bolder", "medium", color
	body := []object{line(title)}
	if n.Text != "" {
		body = append(body, line(run(n.Text)))
	}
	for i, f := range n.Facts {
		name := run(f.Name + ": ")
		name["weight"] = "bolder"
		l := line(name, run(f.Value))
		if i > 0 {
			l["spacing"] = "none"
		}
		body = append(body, l)
	}
	card := object{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.2",
		"body": body, "msteams": object{"width": "Full"},
	}
	if n.Link != "" {
		card["actions"] = []object{{"type": "Action.OpenUrl", "title": "Open in Chaos", "url": n.Link}}
	}
	return object{"type": "message", "attachments": []object{{
		"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil, "content": card,
	}}}
}

func short(s string) string {
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText]) + "…"
	}
	return s
}
