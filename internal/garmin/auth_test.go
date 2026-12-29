package garmin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenExpiration(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		payload string
		valid   bool
		want    time.Duration
	}{
		{"valid", fmt.Sprintf(`{"exp":%d}`, now.Add(time.Hour).Unix()), true, time.Hour},
		{"capped lifetime", fmt.Sprintf(`{"exp":%d}`, now.Add(48*time.Hour).Unix()), true, 24 * time.Hour},
		{"huge expiration", `{"exp":9223372036854775807}`, true, 24 * time.Hour},
		{"expired", fmt.Sprintf(`{"exp":%d}`, now.Add(-time.Minute).Unix()), false, 0},
		{"near expiration", fmt.Sprintf(`{"exp":%d}`, now.Add(time.Minute).Unix()), false, 0},
		{"missing expiration", `{}`, false, 0},
		{"null expiration", `{"exp":null}`, false, 0},
		{"wrong type", `{"exp":"synthetic-private-error"}`, false, 0},
		{"fractional expiration", `{"exp":123.45}`, false, 0},
		{"negative expiration", `{"exp":-1}`, false, 0},
		{"overflow", `{"exp":9223372036854775808}`, false, 0},
		{"malformed payload", `not-json`, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			expiration, err := tokenExpiration(syntheticToken(test.payload, 1), now)
			if test.valid {
				if err != nil || !expiration.Equal(now.Add(test.want)) {
					t.Fatalf("unexpected token lifetime: %v", err)
				}
			} else if err != ErrInvalidToken {
				t.Fatalf("invalid token not safely rejected: %v", err)
			}
		})
	}
	for _, token := range []string{"", "opaque", "a.b", ".e30.signature", "header.e30.", "a.!.c", "a.\r\n.c"} {
		if _, err := tokenExpiration(token, now); err != ErrInvalidToken {
			t.Fatal("malformed JWT not rejected")
		}
	}
}

func TestTokenEndpointFailures(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"wrong format", 200, `{"access_token":"synthetic-private-error"}`, ErrInvalidToken},
		{"empty", 200, "", ErrInvalidToken},
		{"no content", 204, "", ErrInvalidToken},
		{"too large", 200, strings.Repeat("a", maxTokenBytes+1), ErrResponseTooBig},
		{"invalid key", 401, "synthetic-private-error", &HTTPError{StatusCode: 401}},
		{"forbidden key", 403, "synthetic-private-error", &HTTPError{StatusCode: 403}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var dataRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tokenPath {
					dataRequests.Add(1)
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			client, err := NewClient(Config{APIKey: testAPIKey})
			if err != nil {
				t.Fatal(err)
			}
			client.baseURL = server.URL
			_, err = client.DailySleep(context.Background(), "2026-12-01")
			if httpErr, ok := test.want.(*HTTPError); ok {
				assertHTTPError(t, err, httpErr.StatusCode)
			} else if !errors.Is(err, test.want) {
				t.Fatalf("expected %v, got %v", test.want, err)
			}
			if dataRequests.Load() != 0 || client.accessToken != "" || strings.Contains(err.Error(), "synthetic-private-error") {
				t.Fatal("failed exchange reached data routes, cached a bad token, or leaked details")
			}
		})
	}
}
