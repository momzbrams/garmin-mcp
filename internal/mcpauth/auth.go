// Package mcpauth protects the single-owner MCP resource using an external
// OAuth authorization server and RFC 7662 token introspection.
package mcpauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

const Scope = "garmin:read"

var ErrConfig = errors.New("invalid private MCP OAuth configuration")
var errUnavailable = errors.New("OAuth verification temporarily unavailable")

// Config describes a trusted OAuth issuer. ClientID/ClientSecret authenticate
// introspection calls; they are separate from ChatGPT's OAuth client and Garmin.
type Config struct {
	ResourceURL      string
	IssuerURL        string
	IntrospectionURL string
	ClientID         string
	ClientSecret     string
	OwnerSubject     string
}

func (Config) String() string     { return "mcpauth.Config{private configuration: [redacted]}" }
func (c Config) GoString() string { return c.String() }

type Access struct {
	config   Config
	resource *url.URL
	client   *http.Client
	gate     chan struct{}
}

func (a *Access) String() string   { return "mcpauth.Access{private configuration: [redacted]}" }
func (a *Access) GoString() string { return a.String() }

// Close releases idle introspection connections after HTTP shutdown.
func (a *Access) Close() { a.client.CloseIdleConnections() }

// New fails closed for incomplete configuration, non-HTTPS endpoints, or an
// introspection endpoint outside the configured issuer's origin.
func New(cfg Config) (*Access, error) {
	resource, err := secureURL(cfg.ResourceURL)
	if err != nil || resource.Path != "/mcp" {
		return nil, ErrConfig
	}
	issuer, err := secureURL(cfg.IssuerURL)
	if err != nil {
		return nil, ErrConfig
	}
	introspection, err := secureURL(cfg.IntrospectionURL)
	if err != nil || introspection.Host != issuer.Host {
		return nil, ErrConfig
	}
	for _, value := range []string{cfg.ClientID, cfg.ClientSecret, cfg.OwnerSubject} {
		if value == "" || len(value) > 8192 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00") {
			return nil, ErrConfig
		}
	}
	return &Access{
		config: cfg, resource: resource, gate: make(chan struct{}, 8),
		client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func secureURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		u.RawPath != "" || strings.HasSuffix(u.Host, ":") {
		return nil, ErrConfig
	}
	return u, nil
}

// Handler serves public discovery and protects every method of /mcp. TLS must
// terminate at a trusted reverse proxy; forwarded headers never alter policy.
func (a *Access) Handler(next http.Handler) http.Handler {
	metadataPath := "/.well-known/oauth-protected-resource/mcp"
	metadata := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               a.config.ResourceURL,
		AuthorizationServers:   []string{a.config.IssuerURL},
		ScopesSupported:        []string{Scope},
		BearerMethodsSupported: []string{"header"},
	})
	protected := auth.RequireBearerToken(a.verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: "https://" + a.resource.Host + metadataPath,
		Scopes:              []string{Scope},
	})(next)
	mux := http.NewServeMux()
	mux.Handle(metadataPath, metadata)
	mux.Handle("/.well-known/oauth-protected-resource", metadata)
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || len(r.Header.Values("Authorization")) > 1 {
			http.Error(w, "invalid authentication request", http.StatusBadRequest)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+a.resource.Host {
			http.Error(w, "origin denied", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		protected.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !strings.EqualFold(r.Host, a.resource.Host) {
			http.Error(w, "host denied", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type introspectionResponse struct {
	Active    bool            `json:"active"`
	Subject   string          `json:"sub"`
	Issuer    string          `json:"iss"`
	Audience  json.RawMessage `json:"aud"`
	Scope     string          `json:"scope"`
	TokenType string          `json:"token_type"`
	Expires   int64           `json:"exp"`
	NotBefore int64           `json:"nbf"`
}

func (a *Access) verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	if len(token) == 0 || len(token) > 8192 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, auth.ErrInvalidToken
	}
	select {
	case a.gate <- struct{}{}:
		defer func() { <-a.gate }()
	default:
		return nil, errUnavailable
	}
	form := url.Values{"token": {token}, "token_type_hint": {"access_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.config.IntrospectionURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errUnavailable
	}
	// RFC 6749 section 2.3.1 encodes each credential before HTTP Basic.
	req.SetBasicAuth(url.QueryEscape(a.config.ClientID), url.QueryEscape(a.config.ClientSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, err := a.client.Do(req)
	if err != nil {
		return nil, errUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return nil, errUnavailable
	}
	var result introspectionResponse
	if json.Unmarshal(body, &result) != nil {
		return nil, errUnavailable
	}
	now := time.Now().Unix()
	if !result.Active || result.Subject != a.config.OwnerSubject ||
		result.Issuer != a.config.IssuerURL || !audienceContains(result.Audience, a.config.ResourceURL) ||
		!strings.EqualFold(result.TokenType, "Bearer") || result.Expires <= now ||
		result.NotBefore > now {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{
		UserID: result.Subject, Expiration: time.Unix(result.Expires, 0),
		Scopes: strings.Fields(result.Scope),
	}, nil
}

func audienceContains(raw json.RawMessage, resource string) bool {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single == resource
	}
	var multiple []string
	if json.Unmarshal(raw, &multiple) == nil {
		for _, audience := range multiple {
			if audience == resource {
				return true
			}
		}
	}
	return false
}
