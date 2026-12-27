package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agentproto"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// errRefused is an answer that will not change by asking again.
var errRefused = errors.New("the server refused the request")

// client talks to the server. The agent only ever calls out: nothing listens.
type client struct {
	base, token string
	http        *http.Client
}

func newClient(base, token string) *client {
	return &client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{
		// A redirect could carry the token to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// post sends in and decodes the answer into out (nil = ignore). found is false
// for 204. An old lease is storage.ErrStaleLease; any other 4xx is errRefused.
func (c *client) post(ctx context.Context, timeout time.Duration, path string, in, out any) (found bool, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errRefused, err)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNoContent:
		return false, nil
	case res.StatusCode == http.StatusOK:
		if out == nil {
			return true, nil
		}
		return true, json.NewDecoder(res.Body).Decode(out)
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var p struct{ Code, Detail string }
	_ = json.Unmarshal(body, &p)
	err = fmt.Errorf("%s: HTTP %d %s %s", path, res.StatusCode, p.Code, p.Detail)
	switch {
	case res.StatusCode == http.StatusConflict && p.Code == "STALE_LEASE":
		return false, fmt.Errorf("%w (%v)", storage.ErrStaleLease, err)
	case res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests && res.StatusCode != http.StatusRequestTimeout:
		return false, fmt.Errorf("%w: %v", errRefused, err)
	}
	return false, err
}

func (c *client) register(ctx context.Context, r agentproto.Register) (s agentproto.Settings, err error) {
	_, err = c.post(ctx, 10*time.Second, "/agent/register", r, &s)
	return s, err
}

func (c *client) claim(ctx context.Context, r agentproto.Claim) (*agentproto.Assignment, error) {
	var a agentproto.Assignment
	found, err := c.post(ctx, 15*time.Second, "/agent/claim", r, &a)
	if err != nil || !found {
		return nil, err
	}
	return &a, nil
}
