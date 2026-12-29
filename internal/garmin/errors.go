package garmin

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidActivityID = errors.New("garmin: expected a positive int64 activity ID")
	ErrInvalidConfig     = errors.New("garmin: invalid client configuration")
	ErrInvalidDate       = errors.New("garmin: expected a calendar date in YYYY-MM-DD format")
	ErrInvalidRange      = errors.New("garmin: date range is reversed or exceeds the operation limit")
	ErrInvalidPagination = errors.New("garmin: activity pagination is outside the operation limits")
	ErrInvalidToken      = errors.New("garmin: token response is invalid or expires too soon")
	ErrInvalidResponse   = errors.New("garmin: invalid JSON response")
	ErrResponseTooBig    = errors.New("garmin: response exceeds the size limit")
	ErrTransport         = errors.New("garmin: HTTP transport failed")
	ErrNoData            = errors.New("garmin: no data available")
	ErrClosed            = errors.New("garmin: client is closed")
	ErrCacheIO           = errors.New("garmin: cache storage failed")
	ErrCacheUnsafe       = errors.New("garmin: cache requires private directories and regular files")
)

// HTTPError deliberately excludes URLs, response bodies and credentials.
// RetryAfter is the server's requested delay, when available. The client will
// return the error rather than shorten a delay exceeding its retry budget.
type HTTPError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("garmin: HTTP %d", e.StatusCode)
}
