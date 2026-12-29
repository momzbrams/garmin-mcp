package garmin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// All fixtures are synthetic. Tests never use an account, credentials from the
// environment, a public Garmin endpoint, or a file containing personal data.
const testAPIKey = "synthetic-api-key"

func syntheticToken(payload string, generation int) string {
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) +
		fmt.Sprintf(".synthetic-signature-%d", generation)
}

func newTestClient(t *testing.T, dataHandler http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	return newTestClientConfig(t, dataHandler, Config{APIKey: testAPIKey})
}

func newTestClientConfig(t *testing.T, dataHandler http.HandlerFunc, cfg Config) (*Client, *atomic.Int32) {
	t.Helper()
	if cfg.APIKey == "" {
		cfg.APIKey = testAPIKey
	}
	var exchanges atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == tokenPath {
			generation := exchanges.Add(1)
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "ApiKey "+cfg.APIKey ||
				r.Header.Get("Accept") != "*/*" || r.ContentLength != 0 || r.URL.RawQuery != "" {
				t.Error("incorrect token exchange request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, syntheticToken(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix()), int(generation)))
			return
		}
		if r.Method != http.MethodGet || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
			strings.Contains(r.Header.Get("Authorization"), cfg.APIKey) || r.Header.Get("Accept") != "application/json" {
			t.Error("incorrect data request headers or method")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dataHandler(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// An arbitrary endpoint is intentionally unavailable in production config.
	client.baseURL = server.URL
	client.minInterval = 0
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client, &exchanges
}

type virtualClock struct {
	now    time.Time
	delays []time.Duration
}

func useVirtualClock(client *Client) *virtualClock {
	clock := &virtualClock{now: time.Now()}
	client.now = func() time.Time { return clock.now }
	client.sleep = func(ctx context.Context, delay time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		clock.delays = append(clock.delays, delay)
		clock.now = clock.now.Add(delay)
		return nil
	}
	return clock
}

func TestConfig(t *testing.T) {
	t.Parallel()
	for _, cfg := range []Config{
		{}, {APIKey: "contains\r\nheader"}, {APIKey: "embedded space"},
		{APIKey: "non-ascii-é"}, {APIKey: strings.Repeat("k", 8193)},
		{APIKey: testAPIKey, Region: "https://example.invalid"},
		{APIKey: testAPIKey, RequestTimeout: -1},
		{APIKey: testAPIKey, OperationTimeout: -1},
		{APIKey: testAPIKey, MinInterval: -1},
		{APIKey: testAPIKey, MaxRetries: -1},
		{APIKey: testAPIKey, MaxRetries: 6},
		{APIKey: testAPIKey, MaxRetryWait: -1},
	} {
		if _, err := NewClient(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected sanitized configuration error, got %v", err)
		}
	}
	for region, expected := range map[string]string{
		"":     "https://personal.connectapi.garmin.com",
		Global: "https://personal.connectapi.garmin.com",
		China:  "https://personal.connectapi.garmin.cn",
	} {
		cfg := Config{APIKey: testAPIKey, Region: region}
		client, err := NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if client.baseURL != expected || client.http.Timeout != 15*time.Second ||
			client.operationTimeout != 90*time.Second || client.minInterval != time.Second || client.maxRetries != 2 {
			t.Fatal("unexpected official endpoint or conservative defaults")
		}
		for _, value := range []any{cfg, client} {
			for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
				if strings.Contains(fmt.Sprintf(format, value), testAPIKey) {
					t.Fatal("debug representation exposed credentials")
				}
			}
		}
	}
}

func TestHealthReadIntegration(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/usersummary-service/usersummary/daily":
			if r.URL.Query().Get("calendarDate") != "2026-12-01" || len(r.URL.Query()) != 1 {
				t.Error("incorrect daily summary query")
			}
			fmt.Fprint(w, `{"calendarDate":"2026-12-01","totalSteps":0,"restingHeartRate":null,"totalKilocalories":2010.5,"bodyBatteryAtWakeTime":71,"displayName":"synthetic-profile","userProfileId":9223372036854775807,"latitude":45.0,"longitude":-73.0,"coordinates":{"latitude":45.0}}`)
		case "/sleep-service/sleep/dailySleep":
			if r.URL.Query().Get("date") != "2026-12-01" || len(r.URL.Query()) != 1 {
				t.Error("incorrect sleep query")
			}
			fmt.Fprint(w, `{"calendarDate":"2026-12-01","sleepTimeSeconds":28800,"remSleepSeconds":3600,"averageSpO2Value":97.5,"awakeCount":0,"unknownField":{"latitude":45.0}}`)
		case "/sleep-service/sleep/dailySleepSummariesByDate":
			if r.URL.Query().Get("startDate") != "2026-12-01" || r.URL.Query().Get("endDate") != "2026-12-31" || len(r.URL.Query()) != 2 {
				t.Error("incorrect sleep summaries query")
			}
			fmt.Fprint(w, `[{"calendarDate":"2026-12-01","sleepTimeSeconds":28800},{"calendarDate":"2026-12-02","sleepTimeSeconds":null}]`)
		default:
			t.Error("unexpected route")
			w.WriteHeader(http.StatusNotFound)
		}
	})
	summary, err := client.DailySummary(context.Background(), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalSteps == nil || *summary.TotalSteps != 0 || summary.RestingHeartRate != nil ||
		summary.TotalKilocalories == nil || *summary.TotalKilocalories != 2010.5 ||
		summary.BodyBatteryAtWakeTime == nil || *summary.BodyBatteryAtWakeTime != 71 {
		t.Fatal("measurements or null/zero semantics were not preserved")
	}
	sleep, err := client.DailySleep(context.Background(), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if sleep.SleepTimeSeconds == nil || *sleep.SleepTimeSeconds != 28800 || sleep.AwakeCount == nil || *sleep.AwakeCount != 0 {
		t.Fatal("sleep measurements were not preserved")
	}
	summaries, err := client.SleepSummaries(context.Background(), "2026-12-01", "2026-12-31")
	if err != nil || len(summaries) != 2 || summaries[1].SleepTimeSeconds != nil {
		t.Fatalf("unexpected sleep summaries: %v", err)
	}
	if exchanges.Load() != 1 {
		t.Fatal("a valid token should be reused")
	}
	for _, value := range []any{summary, sleep, summaries} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, excluded := range []string{"latitude", "longitude", "coordinates", "synthetic-profile", "userProfile", "unknownField"} {
			if strings.Contains(string(encoded), excluded) {
				t.Fatalf("non-allowlisted field %q escaped into output", excluded)
			}
		}
	}
}

func TestConcurrentRequestsShareTokenAndSerialize(t *testing.T) {
	t.Parallel()
	var active atomic.Int32
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) != 1 {
			t.Error("upstream requests overlapped")
		}
		defer active.Add(-1)
		time.Sleep(time.Millisecond)
		fmt.Fprint(w, `{"calendarDate":"2026-12-01","sleepTimeSeconds":27000}`)
	})
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if exchanges.Load() != 1 {
		t.Fatal("concurrent calls triggered redundant token exchanges")
	}
}

func TestTokenRefresh(t *testing.T) {
	t.Parallel()
	t.Run("near expiration", func(t *testing.T) {
		client, exchanges := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) })
		if _, err := client.DailySummary(context.Background(), "2026-12-01"); err != nil {
			t.Fatal(err)
		}
		client.expiresAt = time.Now().Add(30 * time.Second)
		if _, err := client.DailySummary(context.Background(), "2026-12-01"); err != nil || exchanges.Load() != 2 {
			t.Fatalf("token nearing expiration was not renewed: %v", err)
		}
	})
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprintf("401 permanent=%v", permanent), func(t *testing.T) {
			var requests atomic.Int32
			client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				call := requests.Add(1)
				if permanent || call == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, "synthetic-private-error")
					return
				}
				if !strings.HasSuffix(r.Header.Get("Authorization"), ".synthetic-signature-2") {
					t.Error("401 recovery reused the rejected token")
				}
				fmt.Fprint(w, `{}`)
			})
			_, err := client.DailySleep(context.Background(), "2026-12-01")
			if permanent {
				assertHTTPError(t, err, 401)
				if client.accessToken != "" {
					t.Fatal("rejected token remained cached")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if exchanges.Load() != 2 || requests.Load() != 2 {
				t.Fatal("401 recovery must exchange once and retry once")
			}
		})
	}
}

func TestNonRetryableStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []int{400, 403, 404, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var requests atomic.Int32
			client, exchanges := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(status)
				fmt.Fprint(w, testAPIKey+" synthetic-private-error")
			})
			_, err := client.DailySummary(context.Background(), "2026-12-01")
			assertHTTPError(t, err, status)
			if requests.Load() != 1 || exchanges.Load() != 1 || strings.Contains(err.Error(), testAPIKey) ||
				strings.Contains(err.Error(), "synthetic-private-error") {
				t.Fatal("non-retryable error retried or leaked upstream details")
			}
		})
	}
}

func assertHTTPError(t *testing.T, err error, status int) *HTTPError {
	t.Helper()
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
		t.Fatalf("expected HTTP %d, got %v", status, err)
	}
	return httpErr
}

func TestRetryAfterAndBackoff(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"seconds", "http-date", "backoff"} {
		t.Run(kind, func(t *testing.T) {
			var requests atomic.Int32
			baseTime := time.Now().UTC().Truncate(time.Second)
			client, exchanges := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if call := requests.Add(1); call <= 2 {
					switch kind {
					case "seconds":
						w.Header().Set("Retry-After", "2")
					case "http-date":
						w.Header().Set("Retry-After", baseTime.Add(time.Duration(call)*2*time.Second).Format(http.TimeFormat))
					}
					if kind == "backoff" {
						w.WriteHeader(http.StatusServiceUnavailable)
					} else {
						w.WriteHeader(http.StatusTooManyRequests)
					}
					return
				}
				fmt.Fprint(w, `{"totalSteps":123}`)
			})
			clock := useVirtualClock(client)
			clock.now = baseTime
			result, err := client.DailySummary(context.Background(), "2026-12-01")
			if err != nil || result.TotalSteps == nil || *result.TotalSteps != 123 {
				t.Fatalf("retry did not recover: %v", err)
			}
			if requests.Load() != 3 || exchanges.Load() != 1 || len(clock.delays) != 2 {
				t.Fatal("unexpected retry count or unnecessary token exchange")
			}
			for i, delay := range clock.delays {
				if kind == "backoff" {
					base := time.Second << i
					if delay < base || delay >= base+base/2 {
						t.Fatalf("unexpected exponential backoff: %s", delay)
					}
				} else if delay != 2*time.Second {
					t.Fatalf("Retry-After not respected: %s", delay)
				}
			}
		})
	}
}

func TestRetryLimitAndPersistentCooldown(t *testing.T) {
	t.Parallel()
	t.Run("attempts are bounded", func(t *testing.T) {
		var requests atomic.Int32
		client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		useVirtualClock(client)
		_, err := client.DailySleep(context.Background(), "2026-12-01")
		assertHTTPError(t, err, 429)
		if requests.Load() != 3 {
			t.Fatal("unexpected number of attempts")
		}
	})
	t.Run("long cooldown survives operation failure", func(t *testing.T) {
		var requests atomic.Int32
		client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		clock := useVirtualClock(client)
		_, err := client.DailySleep(context.Background(), "2026-12-01")
		httpErr := assertHTTPError(t, err, 429)
		if httpErr.RetryAfter != 120*time.Second || requests.Load() != 1 || len(clock.delays) != 0 {
			t.Fatal("long Retry-After was shortened or retried")
		}
		client.sleep = func(_ context.Context, delay time.Duration) error {
			if delay != 120*time.Second {
				t.Errorf("cooldown changed between operations: %s", delay)
			}
			return context.DeadlineExceeded
		}
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 1 {
			t.Fatal("next operation ignored the upstream cooldown")
		}
	})
}

func TestRatePolicyIncludesAuthentication(t *testing.T) {
	t.Parallel()
	client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) })
	client.minInterval = time.Second
	clock := useVirtualClock(client)
	for range 2 {
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
			t.Fatal(err)
		}
	}
	if len(clock.delays) != 2 || clock.delays[0] != time.Second || clock.delays[1] != time.Second {
		t.Fatal("rate policy did not include both authentication and data requests")
	}
}

func TestResponseHandling(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"no content", 204, "", ErrNoData},
		{"empty", 200, "", ErrNoData},
		{"whitespace", 200, " \n ", ErrNoData},
		{"null", 200, "null", ErrNoData},
		{"malformed", 200, "synthetic-private-error", ErrInvalidResponse},
		{"type mismatch", 200, `{"totalSteps":"synthetic-private-error"}`, ErrInvalidResponse},
		{"wrong envelope", 200, `[]`, ErrInvalidResponse},
		{"too large", 200, strings.Repeat("x", maxResponseBytes+1), ErrResponseTooBig},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				io.WriteString(w, test.body)
			})
			result, err := client.DailySummary(context.Background(), "2026-12-01")
			if !errors.Is(err, test.want) || result != nil || strings.Contains(err.Error(), "synthetic-private-error") {
				t.Fatalf("response was not safely rejected: %v", err)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	t.Parallel()
	t.Run("before any request", func(t *testing.T) {
		client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected data request") })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := client.DailySleep(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
			t.Fatal("canceled operation reached Garmin")
		}
	})
	t.Run("while queued", func(t *testing.T) {
		client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected data request") })
		client.gate <- struct{}{}
		defer func() { <-client.gate }()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err := client.DailySleep(ctx, "2026-12-01"); !errors.Is(err, context.DeadlineExceeded) || exchanges.Load() != 0 {
			t.Fatal("waiting for the request gate was not cancellable")
		}
	})
	t.Run("while waiting for retry", func(t *testing.T) {
		var requests atomic.Int32
		client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
		})
		client.operationTimeout = 50 * time.Millisecond
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 1 {
			t.Fatalf("retry escaped operation time budget: %v", err)
		}
	})
	t.Run("during an HTTP request", func(t *testing.T) {
		started := make(chan struct{})
		client, _ := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-started
			cancel()
		}()
		if _, err := client.DailySleep(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) {
			t.Fatalf("HTTP cancellation not preserved: %v", err)
		}
	})
}

func TestRedirectsDoNotForwardCredentials(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"token", "data"} {
		t.Run(stage, func(t *testing.T) {
			var forwarded atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				forwarded.Add(1)
				fmt.Fprint(w, `{}`)
			}))
			defer target.Close()
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			})
			if stage == "token" {
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
				}))
				defer origin.Close()
				client.baseURL = origin.URL
			}
			_, err := client.DailySleep(context.Background(), "2026-12-01")
			assertHTTPError(t, err, 307)
			if forwarded.Load() != 0 {
				t.Fatal("credentials were forwarded through a redirect")
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportErrorsAreSanitizedAndBounded(t *testing.T) {
	t.Parallel()
	client, err := NewClient(Config{APIKey: testAPIKey})
	if err != nil {
		t.Fatal(err)
	}
	useVirtualClock(client)
	client.minInterval = 0
	requests := 0
	client.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, fmt.Errorf("synthetic-private-error %s", testAPIKey)
	})
	_, err = client.DailySleep(context.Background(), "2026-12-01")
	if err != ErrTransport || requests != 3 {
		t.Fatalf("transport failure leaked details or retried excessively: %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		value string
		want  time.Duration
		valid bool
	}{
		{"", 0, false}, {"invalid", 0, false}, {"-1", 0, false}, {"1.5", 0, false},
		{"0", 0, true}, {" 2 ", 2 * time.Second, true},
		{now.Add(3 * time.Second).Format(http.TimeFormat), 3 * time.Second, true},
		{now.Add(-time.Hour).Format(http.TimeFormat), 0, true},
		{"999999999999999999999999999999", time.Duration(math.MaxInt64), true},
		{"9223372036854775807", time.Duration(math.MaxInt64), true},
	} {
		got, valid := parseRetryAfter(test.value, now)
		if got != test.want || valid != test.valid {
			t.Errorf("Retry-After %q: got (%s, %v), want (%s, %v)", test.value, got, valid, test.want, test.valid)
		}
	}
}
