package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A reader who leaves a page cancels its requests, and the 503 written to
// nobody was shown on System health as the API failing.
func TestRouteStats_DoesNotCountARequestItsCallerAbandoned(t *testing.T) {
	stats := newRouteStats()
	handler := stats.measure("GET /x", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for _, ctx := range []context.Context{gone, context.Background()} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/x", nil))
	}

	got := stats.snapshot()[0]
	if got.Count != 2 || got.Errors != 1 {
		t.Errorf("count %d, errors %d; want 2 and 1", got.Count, got.Errors)
	}
}
