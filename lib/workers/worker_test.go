package workers_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"

	"github.com/metacensus/library-api/go/kit"

	"github.com/metacensus/workers-app/lib/workers"
)

func serve(t *testing.T, ping func(context.Context) error, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	workers.Handler(slog.New(slog.DiscardHandler), ping).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestReady(t *testing.T) {
	up := func(context.Context) error { return nil }
	down := func(context.Context) error { return errors.New("connection refused") }
	tests := []struct {
		name string
		path string
		ping func(context.Context) error
		want int
	}{
		{"ready while temporal answers", "/ready", up, http.StatusOK},
		{"not ready while temporal is unreachable", "/ready", down, http.StatusServiceUnavailable},
		{"live while temporal is unreachable", "/health", down, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.ping, tt.path)
			assert.Equal(t, tt.want, rec.Code)
			assert.NotEmpty(t, rec.Header().Get(kit.RequestIDHeader))
		})
	}
}

func TestReadyKeepsInboundRequestID(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ready", nil)
	req.Header.Set(kit.RequestIDHeader, "abc-123")
	workers.Handler(slog.New(slog.DiscardHandler), func(context.Context) error { return nil }).ServeHTTP(rec, req)
	require.Equal(t, "abc-123", rec.Header().Get(kit.RequestIDHeader))
}

func TestClientRegistersRequestIDPropagator(t *testing.T) {
	opts := workers.ClientOptions(&workers.Config{}, slog.New(slog.DiscardHandler))
	require.Len(t, opts.ContextPropagators, 1)
	assert.NotNil(t, opts.Logger)

	// The propagator carries the request id of a context into a header and back.
	prop := opts.ContextPropagators[0]
	hw := &headers{}
	require.NoError(t, prop.Inject(kit.WithRequestID(context.Background(), "abc-123"), hw))
	ctx, err := prop.Extract(context.Background(), hw)
	require.NoError(t, err)
	assert.Equal(t, "abc-123", kit.RequestID(ctx))
}

type headers struct{ m map[string]*commonpb.Payload }

func (h *headers) Set(k string, v *commonpb.Payload) {
	if h.m == nil {
		h.m = map[string]*commonpb.Payload{}
	}
	h.m[k] = v
}
func (h *headers) Get(k string) (*commonpb.Payload, bool) { v, ok := h.m[k]; return v, ok }
func (h *headers) ForEachKey(f func(string, *commonpb.Payload) error) error {
	for k, v := range h.m {
		if err := f(k, v); err != nil {
			return err
		}
	}
	return nil
}
