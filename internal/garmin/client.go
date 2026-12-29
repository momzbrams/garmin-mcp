// Package garmin implements a read-only client for the official Garmin Connect
// Personal API. It never accepts a Garmin account password or an arbitrary URL.
package garmin

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	Global = "global"
	China  = "china"

	tokenPath        = "/personalapitoken-service/personal-api/personal-api-key/token"
	maxResponseBytes = 4 << 20
	maxTokenBytes    = 64 << 10
)

// Config zero values select conservative defaults, except that APIKey is
// required. MaxRetries counts additional attempts per HTTP request (default 2,
// maximum 5). MinInterval defaults to one second; this is a project policy,
// not a published Garmin quota. All time budgets include cancellation.
type Config struct {
	APIKey           string
	Region           string
	RequestTimeout   time.Duration
	OperationTimeout time.Duration
	MinInterval      time.Duration
	MaxRetries       int
	MaxRetryWait     time.Duration
	// CacheDir enables persistent health data caching when nonempty. Its
	// parents must be trusted; the directory itself must be private (0700).
	CacheDir    string
	CachePolicy CachePolicy
}

func (Config) String() string     { return "garmin.Config{credentials: [redacted]}" }
func (c Config) GoString() string { return c.String() }

// Client serializes upstream requests, including token exchanges. A caller
// waiting for another request can cancel without waiting for that request.
// Tokens remain in memory and are never exposed by this package's methods.
type Client struct {
	apiKey           string
	baseURL          string
	http             *http.Client
	gate             chan struct{}
	importGate       chan struct{}
	minInterval      time.Duration
	operationTimeout time.Duration
	maxRetries       int
	maxRetryWait     time.Duration
	cache            *jsonCache
	cachePolicy      CachePolicy

	// The gate protects the following state and all token refreshes.
	accessToken string
	expiresAt   time.Time
	nextAllowed time.Time
	closed      bool

	// Private clock and sleep hooks keep retry tests deterministic and fast.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func (*Client) String() string     { return "garmin.Client{credentials: [redacted]}" }
func (c *Client) GoString() string { return c.String() }

func NewClient(cfg Config) (*Client, error) {
	key := strings.TrimSpace(cfg.APIKey)
	if !validCredential(key) || len(key) > 8192 || cfg.RequestTimeout < 0 ||
		cfg.OperationTimeout < 0 || cfg.MinInterval < 0 || cfg.MaxRetries < 0 ||
		cfg.MaxRetries > 5 || cfg.MaxRetryWait < 0 {
		return nil, ErrInvalidConfig
	}
	baseURL := "https://personal.connectapi.garmin.com"
	switch cfg.Region {
	case "", Global:
	case China:
		baseURL = "https://personal.connectapi.garmin.cn"
	default:
		return nil, ErrInvalidConfig
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 15 * time.Second
	}
	if cfg.OperationTimeout == 0 {
		cfg.OperationTimeout = 90 * time.Second
	}
	if cfg.MinInterval == 0 {
		cfg.MinInterval = time.Second
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.MaxRetryWait == 0 {
		cfg.MaxRetryWait = 30 * time.Second
	}
	policy, err := cfg.CachePolicy.withDefaults()
	if err != nil {
		return nil, err
	}
	var cache *jsonCache
	if cfg.CacheDir != "" {
		cache, err = openJSONCache(cfg.CacheDir, baseURL+"\x00"+key)
		if err != nil {
			return nil, err
		}
	}
	return &Client{
		apiKey: key, baseURL: baseURL,
		http: &http.Client{
			Timeout: cfg.RequestTimeout,
			// Never forward Garmin credentials through an HTTP redirect.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		gate: make(chan struct{}, 1), importGate: make(chan struct{}, 1), minInterval: cfg.MinInterval,
		operationTimeout: cfg.OperationTimeout, maxRetries: cfg.MaxRetries,
		maxRetryWait: cfg.MaxRetryWait, now: time.Now, sleep: sleepContext,
		cache: cache, cachePolicy: policy,
	}, nil
}

// Close waits for the current read, closes the cache and idle HTTP connections,
// and prevents future reads. It is safe to call more than once. It does not
// delete stored health measurements. Callers should cancel active work before
// closing during shutdown.
func (c *Client) Close() error {
	c.importGate <- struct{}{}
	defer func() { <-c.importGate }()
	c.gate <- struct{}{}
	defer func() { <-c.gate }()
	if c.closed {
		return nil
	}
	c.closed = true
	c.accessToken, c.apiKey = "", ""
	c.http.CloseIdleConnections()
	if c.cache != nil && c.cache.root.Close() != nil {
		return ErrCacheIO
	}
	return nil
}

func validCredential(value string) bool {
	if value == "" {
		return false
	}
	for i := range len(value) {
		if value[i] <= ' ' || value[i] >= 127 {
			return false
		}
	}
	return true
}

// get is private: callers can only use explicitly implemented official routes.
// readHealth holds the gate and applies the operation deadline to the entire
// read, including cache access, token exchange and any upstream waits.
func (c *Client) get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	if err := c.ensureToken(ctx); err != nil {
		return nil, err
	}
	for refresh := 0; refresh < 2; refresh++ {
		body, err := c.request(ctx, http.MethodGet, path, query,
			"Bearer "+c.accessToken, "application/json", maxResponseBytes)
		httpErr, unauthorized := err.(*HTTPError)
		if !unauthorized || httpErr.StatusCode != http.StatusUnauthorized {
			return body, err
		}
		c.accessToken = ""
		c.expiresAt = time.Time{}
		if refresh == 1 {
			return nil, err
		}
		if err := c.ensureToken(ctx); err != nil {
			return nil, err
		}
	}
	panic("unreachable")
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values,
	authorization, accept string, maxBytes int64) ([]byte, error) {
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if err := c.waitRate(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
		if err != nil {
			return nil, ErrInvalidConfig
		}
		req.Header.Set("Authorization", authorization)
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "garmin-mcp")
		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt == c.maxRetries {
				return nil, ErrTransport
			}
			if err := c.retryWait(ctx, backoff(attempt)); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode == http.StatusOK {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
			resp.Body.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if readErr != nil {
				return nil, ErrTransport
			}
			if int64(len(body)) > maxBytes {
				return nil, ErrResponseTooBig
			}
			return body, nil
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent {
			return nil, nil
		}
		httpErr := &HTTPError{StatusCode: resp.StatusCode}
		if !retryable(resp.StatusCode) {
			return nil, httpErr
		}
		delay, hasRetryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), c.now())
		if hasRetryAfter {
			httpErr.RetryAfter = delay
		} else {
			delay = backoff(attempt)
		}
		// Preserve the upstream cooldown even when this operation gives up.
		if next := c.now().Add(delay); next.After(c.nextAllowed) {
			c.nextAllowed = next
		}
		if attempt == c.maxRetries || delay > c.maxRetryWait {
			return nil, httpErr
		}
		if err := c.sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
	panic("unreachable")
}

func retryable(status int) bool {
	return status == 429 || status == 500 || status == 502 || status == 503 || status == 504
}

func (c *Client) waitRate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay := c.nextAllowed.Sub(c.now()); delay > 0 {
		if err := c.sleep(ctx, delay); err != nil {
			return err
		}
	}
	c.nextAllowed = c.now().Add(c.minInterval)
	return ctx.Err()
}

func (c *Client) retryWait(ctx context.Context, delay time.Duration) error {
	if delay > c.maxRetryWait {
		return ErrTransport
	}
	return c.sleep(ctx, delay)
}

func backoff(attempt int) time.Duration {
	base := time.Second << attempt
	return base + time.Duration(rand.Int64N(int64(base/2)))
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	digits := true
	for _, r := range value {
		if r < '0' || r > '9' {
			digits = false
			break
		}
	}
	if digits {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(math.MaxInt64/int64(time.Second)) {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(seconds) * time.Second, true
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(0, date.Sub(now)), true
	}
	return 0, false
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

// GoString implementations keep common debug formatting from exposing secrets.
var _ fmt.GoStringer = Config{}
var _ fmt.GoStringer = (*Client)(nil)
