// Package toxiproxy disturbs the connections to a dependency through Toxiproxy's
// HTTP API. Every toxic is named chaos-<run-id>-<fault>-until-<unix time>, so a
// sweep can find it without the rollback record, and the watchdog can tell from
// the name alone when nobody needs it any more.
//
// The faults are data, in kinds.go. All of them work the same way.
package toxiproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

const FaultLatency = "toxiproxy.latency"

// Fault is one kind of disturbance.
type Fault struct {
	kind
	base    string
	optedIn []string
	http    *http.Client
	until   time.Time // end time of the next injections; zero = none
}

// New returns one injector per kind. optedIn lists the proxies owners allowed.
func New(apiURL string, optedIn []string) []plugins.Injector {
	var out []plugins.Injector
	for _, k := range kinds {
		out = append(out, newFault(k, apiURL, optedIn))
	}
	return out
}

func newFault(k kind, apiURL string, optedIn []string) *Fault {
	return &Fault{kind: k, base: strings.TrimRight(apiURL, "/"), optedIn: optedIn, http: &http.Client{Timeout: 10 * time.Second}}
}

type params struct {
	Proxy string `yaml:"proxy"`
	// A pointer, so an explicit `toxicity: 0` is rejected by validation
	// instead of being mistaken for "unset" and defaulted to 1 (100%).
	ToxicityP *float64 `yaml:"toxicity"`
	Stream    string   `yaml:"stream"`
	// Everything else: the kind knows its names and limits.
	Numbers map[string]float64 `yaml:",inline"`

	Toxicity float64 `yaml:"-"` // resolved value: ToxicityP or the default 1
}

func (k kind) decode(p map[string]any) (params, error) {
	var v params
	if err := plugins.DecodeParams(p, &v); err != nil {
		return v, err
	}
	v.Toxicity = 1
	if v.ToxicityP != nil {
		v.Toxicity = *v.ToxicityP
	}
	if v.Stream == "" {
		v.Stream = k.stream
	}
	return v, nil
}

func (f *Fault) Info() plugins.Info {
	return plugins.Info{Name: "toxiproxy." + f.name, TargetKind: "toxiproxy", Description: f.description, Params: f.docs()}
}

func (f *Fault) ValidateParams(p map[string]any) error {
	v, err := f.decode(p)
	if err != nil {
		return err
	}
	var bad []string
	if v.Proxy == "" {
		bad = append(bad, "proxy is required")
	}
	_, wrong := f.attributes(v.Numbers)
	bad = append(bad, wrong...)
	if v.Toxicity <= 0 || v.Toxicity > 1 {
		bad = append(bad, "toxicity must be in (0, 1]")
	}
	if v.Stream != "upstream" && v.Stream != "downstream" {
		bad = append(bad, "stream must be upstream or downstream")
	}
	if len(bad) > 0 {
		return fmt.Errorf("toxiproxy.%s params: %s", f.name, strings.Join(bad, "; "))
	}
	return nil
}

type proxy struct {
	Name     string  `json:"name"`
	Listen   string  `json:"listen"`
	Upstream string  `json:"upstream"`
	Enabled  bool    `json:"enabled"`
	Toxics   []toxic `json:"toxics"`
}

type toxic struct {
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	Stream     string         `json:"stream"`
	Toxicity   float64        `json:"toxicity"`
	Attributes map[string]any `json:"attributes"`
}

func (f *Fault) Resolve(ctx context.Context, _ experiment.Target, p map[string]any) ([]plugins.Target, error) {
	v, err := f.decode(p)
	if err != nil {
		return nil, err
	}
	var px proxy
	status, err := f.do(ctx, http.MethodGet, "/proxies/"+v.Proxy, nil, &px)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil // no targets → Error "selector matched no targets"
	}
	t := plugins.Target{
		Kind: "toxiproxy", ID: px.Name, Name: "proxy/" + px.Name,
		Ready: px.Enabled, OptedIn: slices.Contains(f.optedIn, px.Name),
		Meta: map[string]string{"upstream": px.Upstream, "listen": px.Listen},
	}
	if !t.OptedIn {
		t.Reason = "proxy not listed in environment toxiproxy.proxies"
	} else if !t.Ready {
		t.Reason = "proxy disabled"
	}
	return []plugins.Target{t}, nil
}

func (k kind) toxicName(runID string, until time.Time) string {
	name := "chaos-" + runID + "-" + k.name
	if !until.IsZero() {
		name += "-until-" + strconv.FormatInt(until.Unix(), 10)
	}
	return name
}

// A run ID may contain dashes itself.
var toxicNamed = func() *regexp.Regexp {
	var names []string
	for _, k := range kinds {
		names = append(names, k.name)
	}
	return regexp.MustCompile(`^chaos-(.+)-(?:` + strings.Join(names, "|") + `)(?:-until-(\d+))?$`)
}()

// ExpireAt implements plugins.Expirer.
func (f *Fault) ExpireAt(t time.Time) { f.until = t }

func (f *Fault) Inject(ctx context.Context, runID string, t plugins.Target, p map[string]any) (plugins.Undo, error) {
	v, err := f.decode(p)
	if err != nil {
		return nil, err
	}
	attributes, wrong := f.attributes(v.Numbers)
	if len(wrong) > 0 {
		return nil, errors.New(strings.Join(wrong, "; "))
	}
	name := f.toxicName(runID, f.until)
	body := toxic{Name: name, Type: f.toxic, Stream: v.Stream, Toxicity: v.Toxicity, Attributes: attributes}
	status, err := f.do(ctx, http.MethodPost, "/proxies/"+t.ID+"/toxics", body, nil)
	if err != nil {
		return nil, err
	}
	// 409 = a toxic with our name already exists (retry after a timeout): fine.
	if status != http.StatusOK && status != http.StatusConflict {
		return nil, fmt.Errorf("toxiproxy: create toxic on %s: HTTP %d", t.ID, status)
	}
	return plugins.Undo{"proxy": t.ID, "toxic": name}, nil
}

func (f *Fault) Rollback(ctx context.Context, runID string, t plugins.Target, undo plugins.Undo) error {
	proxyName := t.ID
	if undo != nil {
		if undo["proxy"] != "" {
			proxyName = undo["proxy"]
		}
		if undo["toxic"] != "" {
			return f.remove(ctx, proxyName, undo["toxic"])
		}
	}
	// The injection never answered, so its end time, and with it the full name,
	// is unknown: remove whatever this run has here.
	var px proxy
	status, err := f.do(ctx, http.MethodGet, "/proxies/"+proxyName, nil, &px)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status != http.StatusOK {
		return fmt.Errorf("toxiproxy: read proxy %s: HTTP %d", proxyName, status)
	}
	for _, tx := range px.Toxics {
		if strings.HasPrefix(tx.Name, "chaos-"+runID+"-") {
			if err := f.remove(ctx, proxyName, tx.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// remove deletes one toxic. Already gone is success.
func (f *Fault) remove(ctx context.Context, proxyName, name string) error {
	status, err := f.do(ctx, http.MethodDelete, "/proxies/"+proxyName+"/toxics/"+name, nil, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNoContent || status == http.StatusOK || status == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("toxiproxy: delete toxic %s on %s: HTTP %d", name, proxyName, status)
}

func (f *Fault) Verify(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	px, err := f.proxyNow(ctx, t.ID)
	if err != nil {
		return err
	}
	for _, tx := range px.Toxics {
		if strings.HasPrefix(tx.Name, "chaos-"+runID+"-") {
			return fmt.Errorf("%w: toxic %s still on proxy %s", plugins.ErrStillFaulty, tx.Name, t.ID)
		}
	}
	return nil
}

// CheckActive reports ErrFaultLost if our toxic is no longer on the proxy.
// Toxics live in Toxiproxy's memory, so a restart removes them silently.
func (f *Fault) CheckActive(ctx context.Context, runID string, t plugins.Target, undo plugins.Undo) error {
	name := f.toxicName(runID, f.until)
	if undo != nil && undo["toxic"] != "" {
		name = undo["toxic"]
	}
	px, err := f.proxyNow(ctx, t.ID)
	if err != nil {
		if errors.Is(err, plugins.ErrPlatformUnavailable) {
			return err
		}
		return fmt.Errorf("%w: %v", plugins.ErrFaultLost, err)
	}
	for _, tx := range px.Toxics {
		if tx.Name == name {
			return nil
		}
	}
	return fmt.Errorf("%w: toxic %s is no longer on proxy %s (was Toxiproxy restarted?)", plugins.ErrFaultLost, name, t.ID)
}

// proxyNow reads one proxy. Network errors and 5xx mean Toxiproxy can't be
// asked (ErrPlatformUnavailable); a missing proxy is a plain error.
func (f *Fault) proxyNow(ctx context.Context, id string) (proxy, error) {
	var px proxy
	status, err := f.do(ctx, http.MethodGet, "/proxies/"+id, nil, &px)
	switch {
	case err != nil:
		return px, plugins.Unavailable(err)
	case status >= 500:
		return px, plugins.Unavailable(fmt.Errorf("proxy %s: HTTP %d", id, status))
	case status != http.StatusOK:
		return px, fmt.Errorf("proxy %s: HTTP %d", id, status)
	}
	return px, nil
}

// Sweep deletes every toxic named chaos-<runID>-* on every proxy.
func (f *Fault) Sweep(ctx context.Context, runID string) ([]string, error) {
	var all map[string]proxy
	status, err := f.do(ctx, http.MethodGet, "/proxies", nil, &all)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list proxies: HTTP %d", status)
	}
	var removed []string
	for _, px := range all {
		for _, tx := range px.Toxics {
			if !strings.HasPrefix(tx.Name, "chaos-"+runID+"-") {
				continue
			}
			if err := f.remove(ctx, px.Name, tx.Name); err != nil {
				return removed, err
			}
			removed = append(removed, "toxic "+px.Name+"/"+tx.Name)
		}
	}
	return removed, nil
}

func (f *Fault) ManualSteps(runID string, t plugins.Target, undo plugins.Undo) string {
	if undo == nil || undo["toxic"] == "" {
		return fmt.Sprintf("toxiproxy-cli inspect %s   # then remove every toxic whose name starts with chaos-%s-", t.ID, runID)
	}
	name := undo["toxic"]
	return fmt.Sprintf("curl -X DELETE %s/proxies/%s/toxics/%s   # or: toxiproxy-cli toxic remove -n %s %s", f.base, t.ID, name, name, t.ID)
}

// SweepExpired implements plugins.Expirer. It finds the toxics of every kind.
func (f *Fault) SweepExpired(ctx context.Context, now time.Time) (removed, undated []plugins.Leftover, err error) {
	var all map[string]proxy
	status, err := f.do(ctx, http.MethodGet, "/proxies", nil, &all)
	if err != nil {
		return nil, nil, err
	}
	if status != http.StatusOK {
		return nil, nil, fmt.Errorf("list proxies: HTTP %d", status)
	}
	var failed []error
	for _, px := range all {
		for _, tx := range px.Toxics {
			if !strings.HasPrefix(tx.Name, "chaos-") {
				continue // somebody else's
			}
			found := plugins.Leftover{What: "toxic " + px.Name + "/" + tx.Name}
			if m := toxicNamed.FindStringSubmatch(tx.Name); m != nil {
				found.RunID = m[1]
				if s, err := strconv.ParseInt(m[2], 10, 64); err == nil {
					found.Until = time.Unix(s, 0)
				}
			}
			switch {
			case found.Until.IsZero():
				undated = append(undated, found)
			case now.After(found.Until):
				if err := f.remove(ctx, px.Name, tx.Name); err != nil {
					failed = append(failed, err)
					continue
				}
				removed = append(removed, found)
			}
		}
	}
	return removed, undated, errors.Join(failed...)
}

// ListChaosToxics returns every toxic created by chaosctl (any run). Used by the
// e2e invariant check.
func ListChaosToxics(ctx context.Context, apiURL string) ([]string, error) {
	f := newFault(kinds[0], apiURL, nil)
	var all map[string]proxy
	if _, err := f.do(ctx, http.MethodGet, "/proxies", nil, &all); err != nil {
		return nil, err
	}
	var out []string
	for _, px := range all {
		for _, tx := range px.Toxics {
			if strings.HasPrefix(tx.Name, "chaos-") {
				out = append(out, px.Name+"/"+tx.Name)
			}
		}
	}
	return out, nil
}

func (f *Fault) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, f.base+path, body)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("toxiproxy unreachable: %w", err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("toxiproxy: decode %s: %w", path, err)
		}
	} else {
		io.Copy(io.Discard, resp.Body)
	}
	return resp.StatusCode, nil
}
