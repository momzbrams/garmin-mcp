package garmin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const tokenRefreshWindow = time.Minute

// ensureToken is called with the client gate held. JWT expiration is read only
// as a scheduling hint for this outbound credential, never as authorization for
// an inbound MCP caller. The token comes directly from Garmin over HTTPS.
func (c *Client) ensureToken(ctx context.Context) error {
	if c.accessToken != "" && c.expiresAt.After(c.now().Add(tokenRefreshWindow)) {
		return nil
	}
	c.accessToken = ""
	c.expiresAt = time.Time{}
	body, err := c.request(ctx, http.MethodPost, tokenPath, nil,
		"ApiKey "+c.apiKey, "*/*", maxTokenBytes)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(body))
	expiresAt, err := tokenExpiration(token, c.now())
	if err != nil {
		return err
	}
	c.accessToken, c.expiresAt = token, expiresAt
	return nil
}

func tokenExpiration(token string, now time.Time) (time.Time, error) {
	parts := strings.Split(token, ".")
	if !validCredential(token) || len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return time.Time{}, ErrInvalidToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, ErrInvalidToken
	}
	var claims struct {
		ExpiresAt int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.ExpiresAt <= 0 {
		return time.Time{}, ErrInvalidToken
	}
	// Compare integer seconds before constructing a time to reject overflow and
	// cap the cached lifetime at Garmin's documented maximum of 24 hours.
	if claims.ExpiresAt <= now.Add(tokenRefreshWindow).Unix() {
		return time.Time{}, ErrInvalidToken
	}
	expiresAt := now.Add(24 * time.Hour)
	if claims.ExpiresAt < expiresAt.Unix() {
		expiresAt = time.Unix(claims.ExpiresAt, 0)
	}
	return expiresAt, nil
}
