package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
	"github.com/momzbrams/garmin-mcp/internal/mcpauth"
)

func clearOAuth(t *testing.T) {
	t.Helper()
	for _, key := range []string{"MCP_PUBLIC_URL", "MCP_OAUTH_ISSUER", "MCP_OAUTH_INTROSPECTION_URL", "MCP_OAUTH_CLIENT_ID", "MCP_OAUTH_CLIENT_SECRET", "MCP_OAUTH_OWNER_SUBJECT"} {
		t.Setenv(key, "")
	}
}

func TestRejectConfiguration(t *testing.T) {
	clearOAuth(t)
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
	clearOAuth(t)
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

func TestIncompleteOAuthFailsClosed(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	for _, key := range []string{"MCP_PUBLIC_URL", "MCP_OAUTH_ISSUER", "MCP_OAUTH_INTROSPECTION_URL", "MCP_OAUTH_CLIENT_ID", "MCP_OAUTH_CLIENT_SECRET", "MCP_OAUTH_OWNER_SUBJECT"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "synthetic-partial-value")
			if err := run(context.Background(), []string{"-transport=http"}); !errors.Is(err, mcpauth.ErrConfig) {
				t.Fatal("partial OAuth configuration did not fail closed")
			}
		})
	}
}

func TestAuthenticatedHTTPShutdown(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	t.Setenv("MCP_PUBLIC_URL", "https://mcp.example/mcp")
	t.Setenv("MCP_OAUTH_ISSUER", "https://issuer.example")
	t.Setenv("MCP_OAUTH_INTROSPECTION_URL", "https://issuer.example/introspect")
	t.Setenv("MCP_OAUTH_CLIENT_ID", "synthetic-id")
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "synthetic-secret")
	t.Setenv("MCP_OAUTH_OWNER_SUBJECT", "synthetic-owner")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-transport=http", "-listen=0.0.0.0:0"}) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("authenticated HTTP shutdown did not finish")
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

type syntheticImporter struct {
	state garmin.ActivityImport
	err   error
	query garmin.ActivityImportQuery
}

func (s *syntheticImporter) ImportActivityHistory(_ context.Context, q garmin.ActivityImportQuery) (garmin.ActivityImport, error) {
	s.query = q
	return s.state, s.err
}

func TestActivityImportCommandOutput(t *testing.T) {
	id := int64(123)
	fake := &syntheticImporter{state: garmin.ActivityImport{NextStart: 2, Complete: true, Activities: []garmin.Activity{{ActivityID: &id}}}}
	q := garmin.ActivityImportQuery{StartDate: "2026-12-01", EndDate: "2026-12-31", PageSize: 2, MaxPages: 5}
	var out bytes.Buffer
	if err := runActivityImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"activity_count\":1,\"next_start\":2,\"complete\":true}\n" {
		t.Fatalf("command output failed: %v %s", err, out.String())
	}
	out.Reset()
	fake.err = errors.New("synthetic-private-error")
	if err := runActivityImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
		t.Fatal("failed import exposed details or emitted success")
	}
	fake.err = nil
	if err := runActivityImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("failed output was ignored")
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("synthetic output failure") }

func TestActivityImportCommandInvalidArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-activities"},
		{"-start-date=2026-12-01"},
		{"-max-pages=5"},
		{"-import-activities", "-start-date=2026-12-01", "-end-date=2026-12-31", "-max-pages=21"},
		{"-import-activities", "-start-date=2026-12-01", "-end-date=2026-12-31", "-transport=http"},
		{"-import-activities", "-start-date=2026-12-01", "-end-date=2026-12-31"}, // Cache is required, no upstream request.
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("accepted invalid import command: %v", args)
		}
	}
}
