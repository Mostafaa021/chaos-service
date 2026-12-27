// Package prometheus evaluates steady-state queries against the Prometheus
// HTTP API. It never turns "no answer" into a number: unreachable, empty, NaN
// and rejected queries each return a distinct error (design §9).
package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type Client struct {
	base string
	http *http.Client
}

func New(baseURL string) *Client {
	return &Client{base: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 10 * time.Second}}
}

type apiResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

type vectorSample struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

// Query runs an instant query and returns a single value.
// A vector with more than one series is an error: aggregate it (sum, max, …).
func (c *Client) Query(ctx context.Context, expr string) (float64, error) {
	u := c.base + "/api/v1/query?" + url.Values{"query": {expr}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", plugins.ErrMetricsUnavailable, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 500 {
		return 0, fmt.Errorf("%w: HTTP %d", plugins.ErrMetricsUnavailable, resp.StatusCode)
	}
	var r apiResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, fmt.Errorf("%w: unexpected response (HTTP %d)", plugins.ErrMetricsUnavailable, resp.StatusCode)
	}
	if r.Status != "success" {
		return 0, fmt.Errorf("%w: %s: %s", plugins.ErrBadQuery, r.ErrorType, r.Error)
	}
	var raw string
	switch r.Data.ResultType {
	case "scalar":
		var s [2]any
		if err := json.Unmarshal(r.Data.Result, &s); err != nil {
			return 0, fmt.Errorf("%w: bad scalar", plugins.ErrBadQuery)
		}
		raw, _ = s[1].(string)
	case "vector":
		var v []vectorSample
		if err := json.Unmarshal(r.Data.Result, &v); err != nil {
			return 0, fmt.Errorf("%w: bad vector", plugins.ErrBadQuery)
		}
		if len(v) == 0 {
			return 0, plugins.ErrNoData
		}
		if len(v) > 1 {
			return 0, fmt.Errorf("%w: query returned %d series, aggregate it to one (e.g. sum(...))", plugins.ErrBadQuery, len(v))
		}
		raw, _ = v[0].Value[1].(string)
	default:
		return 0, fmt.Errorf("%w: unsupported result type %q", plugins.ErrBadQuery, r.Data.ResultType)
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: value %q", plugins.ErrBadQuery, raw)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, plugins.ErrNotANumber
	}
	return f, nil
}
