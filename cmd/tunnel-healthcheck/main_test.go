package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthStatusAndRedirectRefusal(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable, http.StatusUnauthorized, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			targetCalled := false
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetCalled = true
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target.URL)
				w.WriteHeader(status)
			}))
			defer server.Close()
			if got := healthy(server.URL); got != (status == http.StatusOK) {
				t.Fatalf("status %d: healthy = %v", status, got)
			}
			if targetCalled {
				t.Fatal("probe followed a redirect")
			}
		})
	}
}

func TestClosedListenerIsUnhealthy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	if healthy(server.URL) {
		t.Fatal("closed listener is healthy")
	}
}
