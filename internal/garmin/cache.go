package garmin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"time"
)

const (
	cacheVersion  = 1
	maxCacheBytes = maxResponseBytes + 1024
)

// CachePolicy controls freshness, not deletion. Zero fields use defaults:
// recent dates 15 minutes, historical dates 30 days, missing/empty data 5 minutes.
// A recent request ends on or after seven UTC dates before retrieval (future
// dates are also recent). Garmin calendar dates themselves are not converted.
type CachePolicy struct {
	RecentTTL  time.Duration
	HistoryTTL time.Duration
	MissingTTL time.Duration
}

func (p CachePolicy) withDefaults() (CachePolicy, error) {
	if p.RecentTTL < 0 || p.HistoryTTL < 0 || p.MissingTTL < 0 {
		return p, ErrInvalidConfig
	}
	if p.RecentTTL == 0 {
		p.RecentTTL = 15 * time.Minute
	}
	if p.HistoryTTL == 0 {
		p.HistoryTTL = 30 * 24 * time.Hour
	}
	if p.MissingTTL == 0 {
		p.MissingTTL = 5 * time.Minute
	}
	return p, nil
}

type cacheRequest struct {
	dataset string
	start   string
	end     string
}

func (p CachePolicy) fresh(entry cacheEntry, req cacheRequest, now time.Time) bool {
	if entry.FetchedAt.IsZero() || entry.FetchedAt.After(now) {
		return false
	}
	ttl := p.HistoryTTL
	// Classify at retrieval time so a short-lived entry cannot become fresh
	// again simply because its calendar date has aged out of the recent window.
	if req.end == "" || req.end >= entry.FetchedAt.UTC().AddDate(0, 0, -7).Format(time.DateOnly) {
		ttl = p.RecentTTL
	}
	data := bytes.TrimSpace(entry.Data)
	if entry.Missing || bytes.Equal(data, []byte("[]")) || bytes.Equal(data, []byte("{}")) {
		ttl = p.MissingTTL
	}
	return now.Sub(entry.FetchedAt) < ttl
}

type cacheEntry struct {
	Version   int             `json:"version"`
	Key       string          `json:"key"`
	FetchedAt time.Time       `json:"fetchedAt"`
	Missing   bool            `json:"missing,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// jsonCache stores one atomic record per exact request. Different API keys or
// regions cannot reuse each other's records. No credential or token is stored;
// the one-way scope digest is used only to derive opaque file names.
type jsonCache struct {
	root  *os.Root
	scope [sha256.Size]byte
}

func openJSONCache(dir, scope string) (*jsonCache, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if os.MkdirAll(dir, 0700) != nil {
			return nil, ErrCacheIO
		}
		info, err = os.Lstat(dir)
	}
	if err != nil {
		return nil, ErrCacheIO
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrCacheUnsafe
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrCacheIO
	}
	// Recheck the opened directory as well as its configured name. Subsequent
	// file operations remain confined to this handle, including across renames.
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0077 != 0 {
		root.Close()
		return nil, ErrCacheUnsafe
	}
	return &jsonCache{root: root, scope: sha256.Sum256([]byte("garmin-cache-v1\x00" + scope))}, nil
}

func (s *jsonCache) key(req cacheRequest) string {
	hash := sha256.New()
	hash.Write(s.scope[:])
	hash.Write([]byte("\x00" + req.dataset + "\x00" + req.start + "\x00" + req.end))
	return hex.EncodeToString(hash.Sum(nil))
}

func privateRegular(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func (s *jsonCache) checkRoot() error {
	info, err := s.root.Stat(".")
	if err != nil {
		return ErrCacheIO
	}
	if info.Mode().Perm()&0077 != 0 {
		return ErrCacheUnsafe
	}
	return nil
}

// load treats malformed, incompatible and oversized records as cache misses.
// Unsafe filesystem objects and actual I/O failures remain explicit errors.
func (s *jsonCache) load(ctx context.Context, key string) (cacheEntry, bool, error) {
	var entry cacheEntry
	if err := ctx.Err(); err != nil {
		return entry, false, err
	}
	if err := s.checkRoot(); err != nil {
		return entry, false, err
	}
	info, err := s.root.Lstat(key + ".json")
	if errors.Is(err, os.ErrNotExist) {
		return entry, false, nil
	}
	if err != nil {
		return entry, false, ErrCacheIO
	}
	if !privateRegular(info) {
		return entry, false, ErrCacheUnsafe
	}
	file, err := s.root.Open(key + ".json")
	if err != nil {
		return entry, false, ErrCacheIO
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return entry, false, ErrCacheIO
	}
	if !privateRegular(opened) {
		return entry, false, ErrCacheUnsafe
	}
	body, err := io.ReadAll(io.LimitReader(file, maxCacheBytes+1))
	if err != nil {
		return entry, false, ErrCacheIO
	}
	if err := ctx.Err(); err != nil {
		return entry, false, err
	}
	if len(body) > maxCacheBytes {
		return entry, false, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&entry) != nil || decoder.Decode(new(any)) != io.EOF ||
		entry.Version != cacheVersion || entry.Key != key || entry.FetchedAt.IsZero() ||
		(entry.Missing && len(entry.Data) != 0) || (!entry.Missing && len(entry.Data) == 0) {
		return cacheEntry{}, false, nil
	}
	return entry, true, nil
}

// save writes and syncs a private temporary file, then replaces the old record
// with one rename and syncs the directory. A failure before rename preserves
// the previous record. Leftover temporary files from a crash are never read.
// The target deployment is a Linux filesystem supporting atomic rename/fsync.
func (s *jsonCache) save(ctx context.Context, entry cacheEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkRoot(); err != nil {
		return err
	}
	name := entry.Key + ".json"
	if info, err := s.root.Lstat(name); err == nil {
		if !privateRegular(info) {
			return ErrCacheUnsafe
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrCacheIO
	}
	body, err := json.Marshal(entry)
	if err != nil || len(body) > maxCacheBytes {
		return ErrCacheIO
	}
	temp := ".tmp-" + rand.Text()
	file, err := s.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrCacheIO
	}
	defer s.root.Remove(temp)
	_, writeErr := file.Write(body)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return ErrCacheIO
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.root.Rename(temp, name) != nil {
		return ErrCacheIO
	}
	directory, err := s.root.Open(".")
	if err != nil {
		return ErrCacheIO
	}
	syncErr := directory.Sync()
	closeErr = directory.Close()
	if syncErr != nil || closeErr != nil {
		return ErrCacheIO
	}
	return ctx.Err()
}

// healthData constrains persistence to the explicitly allowlisted models.
type healthData interface {
	DailySummary | Sleep | []Sleep | HRV | []BodyBatteryReport | []WeightEntry | []VO2MaxSummary | []StressSummary | HeartRate | SpO2 | []Activity | ActivityDetails | []SimpleActivityType | []ActivityWorkout
}

func readHealth[T healthData](ctx context.Context, c *Client, req cacheRequest, path string, query url.Values, checks ...func(T) bool) (T, error) {
	var result T
	valid := func(value T) bool {
		if !validHealthDates(value, req) {
			return false
		}
		for _, check := range checks {
			if !check(value) {
				return false
			}
		}
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, c.operationTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	if c.closed {
		return result, ErrClosed
	}
	var key string
	if c.cache != nil {
		key = c.cache.key(req)
		entry, found, err := c.cache.load(ctx, key)
		if err != nil {
			return result, err
		}
		if found && c.cachePolicy.fresh(entry, req, c.now()) {
			if entry.Missing {
				return result, ErrNoData
			}
			if decodeData(entry.Data, &result) == nil && valid(result) {
				return result, nil
			}
			// Discard partially decoded corrupt data before a new fetch.
			result = *new(T)
		}
	}
	body, err := c.get(ctx, path, query)
	if err != nil {
		return result, err
	}
	err = decodeData(body, &result)
	if err != nil && err != ErrNoData {
		return *new(T), err
	}
	if err == nil && !valid(result) {
		return *new(T), ErrInvalidResponse
	}
	if c.cache != nil {
		entry := cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Missing: err == ErrNoData}
		if !entry.Missing {
			var encodeErr error
			entry.Data, encodeErr = json.Marshal(result)
			if encodeErr != nil {
				return *new(T), ErrCacheIO
			}
		}
		if saveErr := c.cache.save(ctx, entry); saveErr != nil {
			return *new(T), saveErr
		}
	}
	return result, err
}

// Verify dates and the bounded activity time/type strings before persistence,
// so these fields cannot carry free text or unrelated periods.
// Missing dates are preserved for compatibility with optional upstream fields.
func validHealthDates[T healthData](data T, req cacheRequest) bool {
	valid := func(date string) bool {
		if date == "" {
			return true
		}
		_, err := parseDate(date)
		return err == nil && date >= req.start && date <= req.end
	}
	switch value := any(data).(type) {
	case []ActivityWorkout:
		return validActivityWorkouts(value)
	case []SimpleActivityType:
		return validActivityTypes(value)
	case ActivityDetails:
		return validActivityDetails(value)
	case []Activity:
		for _, item := range value {
			if !validActivity(item, req.start, req.end) {
				return false
			}
		}
	case DailySummary:
		return valid(value.CalendarDate)
	case Sleep:
		return valid(value.CalendarDate)
	case HRV:
		return value.Summary == nil || valid(value.Summary.CalendarDate)
	case HeartRate:
		return value.CalendarDate == nil || valid(value.CalendarDate.LocalDate)
	case SpO2:
		return valid(value.CalendarDate)
	case []Sleep:
		for _, item := range value {
			if !valid(item.CalendarDate) {
				return false
			}
		}
	case []BodyBatteryReport:
		for _, item := range value {
			if !valid(item.Date) {
				return false
			}
		}
	case []WeightEntry:
		for _, item := range value {
			if !valid(item.CalendarDate) {
				return false
			}
		}
	case []StressSummary:
		for _, item := range value {
			if !valid(item.CalendarDate) {
				return false
			}
		}
	case []VO2MaxSummary:
		for _, item := range value {
			for _, measurement := range []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing} {
				if measurement != nil && !valid(measurement.CalendarDate) {
					return false
				}
			}
		}
	}
	return true
}
