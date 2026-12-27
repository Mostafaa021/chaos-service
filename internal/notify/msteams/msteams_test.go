package msteams

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/notify"
)

// channel is a stand-in for the workflow of a Teams channel.
func channel(t *testing.T, status int) (address string, got *[]string) {
	got = &[]string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.Header.Get("Content-Type"))
		}
		*got = append(*got, string(b))
		if status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	return s.URL + "/workflows/1?sig=top-secret", got
}

func TestTheCardIsWhatTeamsExpects(t *testing.T) {
	address, got := channel(t, http.StatusAccepted)
	s, err := New(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "", notify.Notice{Level: notify.Problem, Title: "Weakness found: [click](http://bad.example)", Text: "The **services** broke.",
		Facts: []notify.Fact{{Name: "Environment", Value: "mesh"}, {Name: "Reason", Value: strings.Repeat("ä", 20000)}}, Link: "https://chaos.test/runs/r1"}); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || len((*got)[0]) > 28<<10 {
		t.Fatalf("%d messages, %d bytes", len(*got), len((*got)[0]))
	}
	var m struct {
		Type        string
		Attachments []struct {
			ContentType string
			Content     struct {
				Type, Version string
				Body          []struct {
					Type    string
					Text    *string
					Inlines []struct{ Type, Text, Color string }
				}
				Actions []struct{ Type, URL string }
			}
		}
	}
	if err := json.Unmarshal([]byte((*got)[0]), &m); err != nil {
		t.Fatal(err)
	}
	if m.Type != "message" || len(m.Attachments) != 1 || m.Attachments[0].ContentType != "application/vnd.microsoft.card.adaptive" {
		t.Fatalf("%+v", m)
	}
	c := m.Attachments[0].Content
	if c.Type != "AdaptiveCard" || c.Version != "1.2" || len(c.Body) != 4 || len(c.Actions) != 1 || c.Actions[0].Type != "Action.OpenUrl" || c.Actions[0].URL != "https://chaos.test/runs/r1" {
		t.Fatalf("%+v", c)
	}
	for _, b := range c.Body { // Teams reads Markdown in every other element
		if b.Type != "RichTextBlock" || b.Text != nil {
			t.Fatalf("%+v", b)
		}
		for _, r := range b.Inlines {
			if r.Type != "TextRun" {
				t.Fatalf("%+v", r)
			}
		}
	}
	if h := c.Body[0].Inlines[0]; h.Text != "Weakness found: [click](http://bad.example)" || h.Color != "attention" {
		t.Fatalf("%+v", h)
	}
	if v := c.Body[3].Inlines[1].Text; len([]rune(v)) != maxText+1 {
		t.Fatalf("%d characters", len([]rune(v)))
	}
}

func TestATeamWithoutAChannelUsesTheCommonOne(t *testing.T) {
	common, all := channel(t, 200)
	shop, own := channel(t, 200)
	s, err := New(common, map[string]string{"Shop": shop})
	if err != nil {
		t.Fatal(err)
	}
	for _, team := range []string{"", "Pay", "shop", "SHOP"} {
		if err := s.Send(context.Background(), team, notify.Notice{Title: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(*all) != 2 || len(*own) != 2 {
		t.Fatal(len(*all), len(*own))
	}
}

func TestNoErrorContainsTheAddress(t *testing.T) {
	refused, _ := channel(t, http.StatusUnauthorized)
	moved, seen := channel(t, http.StatusFound)
	gone := httptest.NewServer(nil)
	gone.Close()
	for _, tc := range []struct{ address, want string }{
		{refused, "Teams answered 401"},
		{moved, "Teams answered 302"},
		{gone.URL + "/x?sig=top-secret", "Teams can't be reached"},
	} {
		s, err := New(tc.address, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.Send(context.Background(), "", notify.Notice{Title: "hi"})
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%v, want %q", err, tc.want)
		}
	}
	if len(*seen) != 1 {
		t.Errorf("a redirect must not be followed: %d requests", len(*seen))
	}
	for _, bad := range []string{"top-secret", "ftp://h/secret", "https://", "http://h/%zz-secret", ""} {
		if _, err := New(bad, nil); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", bad, err)
		}
		if _, err := New(refused, map[string]string{"Shop": bad}); err == nil || !strings.Contains(err.Error(), "team Shop") || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
