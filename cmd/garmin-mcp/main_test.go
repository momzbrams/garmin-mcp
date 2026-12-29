package main

import (
	"context"
	"testing"
	"time"
)

func TestRejectConfiguration(t *testing.T) {
	t.Setenv("GARMIN_API_KEY", "")
	for _, args := range [][]string{
		{"-transport=invalid"}, {"-transport=http", "-listen=0.0.0.0:8080"},
		{"-transport=http", "-listen=example.com:8080"}, {"unexpected"}, {},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("accepted invalid configuration: %v", args)
		}
	}
}

func TestHTTPShutdown(t *testing.T) {
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-transport=http", "-listen=127.0.0.1:0"}) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP shutdown did not finish")
	}
}

func TestLoopbackAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080", "127.0.0.2:0"} {
		if !loopbackAddress(address) {
			t.Fatalf("rejected loopback %s", address)
		}
	}
	for _, address := range []string{":8080", "0.0.0.0:8080", "[::]:8080", "localhost:8080", "127.0.0.1", "192.168.1.1:8080"} {
		if loopbackAddress(address) {
			t.Fatalf("accepted unsafe bind %s", address)
		}
	}
}
