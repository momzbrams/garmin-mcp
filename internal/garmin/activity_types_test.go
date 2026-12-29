package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const typeCatalogueFixture = `[{"key":"cycling","parent":null,"displayName":"private-name","gps":{"latitude":45},"userProfileId":123},{"key":"gravel_cycling","parent":"cycling","description":"private-name","coordinates":[45,-73]},{"key":"running"},{"key":"trail_running","parent":"running"}]`

func assertTypeCataloguePrivacy(t *testing.T, body []byte) {
	t.Helper()
	for _, excluded := range []string{"private-name", "displayName", "description", "gps", "latitude", "coordinates", "userProfile"} {
		if strings.Contains(string(body), excluded) {
			t.Fatalf("catalogue retained excluded data %q", excluded)
		}
	}
}

func TestActivityTypesContractAndFiltering(t *testing.T) {
	t.Parallel()
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity-service/activity/activityTypes/simple" || r.URL.RawQuery != "" {
			t.Error("incorrect catalogue request")
		}
		fmt.Fprint(w, typeCatalogueFixture)
	})
	items, err := client.ActivityTypes(context.Background())
	if err != nil || len(items) != 4 {
		t.Fatalf("catalogue read failed: %v", err)
	}
	for i, want := range []string{"cycling", "gravel_cycling", "running", "trail_running"} {
		if items[i].Key != want {
			t.Fatal("catalogue order/key changed")
		}
	}
	if items[0].Parent != nil || items[2].Parent != nil || items[1].Parent == nil || *items[1].Parent != "cycling" || items[3].Parent == nil || *items[3].Parent != "running" {
		t.Fatal("parent relationships changed")
	}
	body, _ := json.Marshal(items)
	assertTypeCataloguePrivacy(t, body)
}

func TestActivityTypesErrorsAndOptionalFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", `[]`, 200, nil}, {"missing", `[{}]`, 200, nil}, {"null fields", `[{"key":null,"parent":null}]`, 200, nil}, {"empty fields", `[{"key":"","parent":""}]`, 200, nil},
		{"no data", "", 204, ErrNoData}, {"null", "null", 200, ErrNoData}, {"malformed", `[{"private-name":`, 200, ErrInvalidResponse}, {"wrong shape", `{}`, 200, ErrInvalidResponse},
		{"key type", `[{"key":42}]`, 200, ErrInvalidResponse}, {"parent type", `[{"parent":{}}]`, 200, ErrInvalidResponse}, {"free text", `[{"key":"private name"}]`, 200, ErrInvalidResponse}, {"URL parent", `[{"key":"running","parent":"https://private.invalid"}]`, 200, ErrInvalidResponse},
		{"long key", `[{"key":"` + strings.Repeat("a", 65) + `"}]`, 200, ErrInvalidResponse}, {"uppercase key", `[{"key":"Running"}]`, 200, ErrInvalidResponse}, {"non ASCII", `[{"key":"vélo"}]`, 200, ErrInvalidResponse}, {"numeric prefix", `[{"key":"1running"}]`, 200, ErrInvalidResponse},
		{"too many", `[` + strings.Repeat(`{},`, 1000) + `{}]`, 200, ErrInvalidResponse},
		{"forbidden", "private-name", 403, &HTTPError{StatusCode: 403}}, {"rate limit", "private-name", 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, Config{CacheDir: dir})
			items, err := client.ActivityTypes(context.Background())
			var expectedHTTP *HTTPError
			if errors.As(tc.want, &expectedHTTP) {
				assertHTTPError(t, err, expectedHTTP.StatusCode)
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if err != nil && (items != nil || strings.Contains(err.Error(), "private-name")) {
				t.Fatal("partial catalogue or private error")
			}
			if err == nil && items == nil {
				t.Fatal("successful catalogue became null")
			}
			if tc.want == ErrInvalidResponse {
				files, _ := os.ReadDir(dir)
				if len(files) != 0 {
					t.Fatal("invalid catalogue was persisted")
				}
			}
		})
	}
}

func TestActivityTypesBoundariesAndCancellation(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"key":"`+"a"+strings.Repeat("_1", 31)+"a"+`"},`+strings.Repeat(`{},`, 998)+`{}]`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ActivityTypes(ctx); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("canceled catalogue read authenticated")
	}
	items, err := client.ActivityTypes(context.Background())
	if err != nil || len(items) != 1000 || len(items[0].Key) != 64 {
		t.Fatal("valid catalogue boundary rejected", err)
	}
}

func TestActivityTypesCacheRestartFreshnessAndValidation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, typeCatalogueFixture) }
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	clock := useVirtualClock(client)
	first, err := client.ActivityTypes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(first)
	first[0].Key = "changed"
	*first[1].Parent = "changed"
	second, err := client.ActivityTypes(context.Background())
	got, _ := json.Marshal(second)
	if err != nil || string(got) != string(want) || reads.Load() != 1 {
		t.Fatal("mutable catalogue cache", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	restarted.now = func() time.Time { return clock.now }
	items, err := restarted.ActivityTypes(context.Background())
	got, _ = json.Marshal(items)
	if err != nil || string(got) != string(want) || exchanges.Load() != 0 || reads.Load() != 1 {
		t.Fatal("restart catalogue cache miss", err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("expected one catalogue record")
	}
	path := filepath.Join(dir, files[0].Name())
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("catalogue record not private")
	}
	info, err = os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("catalogue directory not private")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertTypeCataloguePrivacy(t, body)
	var entry cacheEntry
	if json.Unmarshal(body, &entry) != nil {
		t.Fatal("invalid cache metadata")
	}
	entry.Data = json.RawMessage(`[{"key":"running","parent":"private name"}]`)
	if err := restarted.cache.save(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	items, err = restarted.ActivityTypes(context.Background())
	got, _ = json.Marshal(items)
	if err != nil || string(got) != string(want) || reads.Load() != 2 {
		t.Fatal("invalid cached keys were served", err)
	}
	clock.now = clock.now.Add(time.Second)
	if _, err := restarted.ActivityTypes(context.Background()); err != nil || reads.Load() != 3 {
		t.Fatal("catalogue did not expire at recent TTL", err)
	}
}
