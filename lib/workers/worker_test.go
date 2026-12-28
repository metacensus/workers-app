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
