package docker

import (
	"context"
	"fmt"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// Engine implements API with the Docker Engine SDK.
type Engine struct{ c *client.Client }

// NewEngine connects using DOCKER_HOST etc., or host if given.
func NewEngine(host string) (*Engine, error) {
	opts := []client.Opt{client.FromEnv}
	if host != "" {
		opts = append(opts, client.WithHost(host))
	}
	c, err := client.New(opts...)
	if err != nil {
		return nil, err
	}
	return &Engine{c: c}, nil
}

func (e *Engine) List(ctx context.Context, labels map[string]string) ([]Container, error) {
	f := client.Filters{}
	for k, v := range labels {
		f = f.Add("label", k+"="+v)
	}
	res, err := e.c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(res.Items))
	for _, s := range res.Items {
		name := s.ID[:12]
		if len(s.Names) > 0 {
			name = strings.TrimPrefix(s.Names[0], "/")
		}
		ct := Container{ID: s.ID, Name: name, Labels: s.Labels, State: string(s.State)}
		if s.Health != nil {
			ct.Health = string(s.Health.Status)
		}
		out = append(out, ct)
	}
	return out, nil
}

func (e *Engine) Inspect(ctx context.Context, id string) (Container, error) {
	res, err := e.c.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return Container{}, fmt.Errorf("%w: %s", ErrNoSuchContainer, id)
	}
	if err != nil {
		return Container{}, err
	}
	r := res.Container
	ct := Container{ID: r.ID, Name: strings.TrimPrefix(r.Name, "/")}
	if r.Config != nil {
		ct.Labels = r.Config.Labels
	}
	if r.State != nil {
		ct.State = string(r.State.Status)
		if r.State.Health != nil {
			ct.Health = string(r.State.Health.Status)
		}
	}
	return ct, nil
}

func (e *Engine) Stop(ctx context.Context, id string, timeoutSec int) error {
	t := timeoutSec
	_, err := e.c.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &t})
	return err
}

func (e *Engine) Start(ctx context.Context, id string) error {
	_, err := e.c.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

func (e *Engine) Pause(ctx context.Context, id string) error {
	_, err := e.c.ContainerPause(ctx, id, client.ContainerPauseOptions{})
	return err
}

func (e *Engine) Unpause(ctx context.Context, id string) error {
	_, err := e.c.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{})
	return err
}

func (e *Engine) CreateMarker(ctx context.Context, name string, labels map[string]string) error {
	_, err := e.c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: name, Labels: labels})
	return err
}

func (e *Engine) ListMarkers(ctx context.Context, labels map[string]string) ([]Marker, error) {
	f := client.Filters{}
	for k, v := range labels {
		f = f.Add("label", k+"="+v)
	}
	res, err := e.c.VolumeList(ctx, client.VolumeListOptions{Filters: f})
	if err != nil {
		return nil, err
	}
	out := make([]Marker, 0, len(res.Items))
	for _, v := range res.Items {
		out = append(out, Marker{Name: v.Name, Labels: v.Labels})
	}
	return out, nil
}

func (e *Engine) RemoveMarker(ctx context.Context, name string) error {
	_, err := e.c.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}
