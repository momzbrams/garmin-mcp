package garmin

import "context"

// SimpleActivityType is the allowlist of Garmin's SimpleActivityTypeDTO. Parent
// is absent/null for root types. No profile, location or free text is retained.
type SimpleActivityType struct {
	Key    string  `json:"key,omitempty"`
	Parent *string `json:"parent,omitempty"`
}

// ActivityTypes reads the system catalogue in Garmin's returned order. Empty
// date bounds reuse the recent TTL, independently of dated activity caches.
func (c *Client) ActivityTypes(ctx context.Context) ([]SimpleActivityType, error) {
	return readHealth[[]SimpleActivityType](ctx, c, cacheRequest{"activity-types", "", ""},
		"/activity-service/activity/activityTypes/simple", nil)
}

func validActivityTypes(items []SimpleActivityType) bool {
	// A local output limit, not a documented Garmin catalogue size. Never truncate.
	if len(items) > 1000 {
		return false
	}
	for _, item := range items {
		if !validActivityTypeKey(item.Key) || (item.Parent != nil && !validActivityTypeKey(*item.Parent)) {
			return false
		}
	}
	return true
}
