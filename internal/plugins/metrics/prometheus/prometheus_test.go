package prometheus

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

func serve(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
}

func TestQuery(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   float64
		err    error
	}{
		{"vector", 200, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"0.25"]}]}}`, 0.25, nil},
		{"scalar", 200, `{"status":"success","data":{"resultType":"scalar","result":[1,"3"]}}`, 3, nil},
		{"empty is never zero", 200, `{"status":"success","data":{"resultType":"vector","result":[]}}`, 0, plugins.ErrNoData},
		{"NaN (0/0 with no traffic)", 200, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"NaN"]}]}}`, 0, plugins.ErrNotANumber},
		{"+Inf", 200, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"+Inf"]}]}}`, 0, plugins.ErrNotANumber},
		{"many series", 200, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"a":"1"},"value":[1,"1"]},{"metric":{"a":"2"},"value":[1,"2"]}]}}`, 0, plugins.ErrBadQuery},
		{"bad query", 400, `{"status":"error","errorType":"bad_data","error":"parse error"}`, 0, plugins.ErrBadQuery},
		{"server error", 503, `oops`, 0, plugins.ErrMetricsUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := serve(c.status, c.body)
			defer s.Close()
			got, err := New(s.URL).Query(context.Background(), "up")
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("err = %v, want %v", err, c.err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestUnreachable(t *testing.T) {
	s := serve(200, "")
	url := s.URL
	s.Close()
	if _, err := New(url).Query(context.Background(), "up"); !errors.Is(err, plugins.ErrMetricsUnavailable) {
		t.Fatalf("err = %v, want ErrMetricsUnavailable", err)
	}
}
