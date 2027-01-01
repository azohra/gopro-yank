package gopro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientOptionsAndAuthCookieOnly(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie("gp_access_token"); err != nil || cookie.Value != "tok-123" {
			t.Errorf("unexpected access token cookie: %v %v", cookie, err)
		}
		if _, err := r.Cookie("gp_user_id"); err == nil {
			t.Error("unexpected gp_user_id cookie")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"uuid": "user-42"}})
	}))
	defer server.Close()

	customHTTP := &http.Client{Timeout: 5 * time.Second}
	client, userID, err := Connect(context.Background(), "tok-123", "", WithBaseURL(server.URL+"/"), WithHTTPClient(customHTTP))
	if err != nil {
		t.Fatal(err)
	}
	if client.HTTP != customHTTP {
		t.Fatal("WithHTTPClient option was not applied")
	}
	if client.BaseURL != server.URL {
		t.Fatalf("unexpected BaseURL: %q", client.BaseURL)
	}
	if userID != "user-42" {
		t.Fatalf("got userID %q, want user-42", userID)
	}
}

func TestParseRetryAfterFloatDateAndClamp(t *testing.T) {
	t.Parallel()
	fallback := 2 * time.Second

	if got := parseRetryAfter("1.5", fallback); got != 1500*time.Millisecond {
		t.Fatalf("float seconds: got %v, want 1.5s", got)
	}
	if got := parseRetryAfter("-5", fallback); got != 0 {
		t.Fatalf("negative seconds: got %v, want 0", got)
	}
	if got := parseRetryAfter("999", fallback); got != maxRetryAfterDelay {
		t.Fatalf("over-max seconds: got %v, want %v", got, maxRetryAfterDelay)
	}
	if got := parseRetryAfter("NaN", fallback); got != fallback {
		t.Fatalf("NaN should use fallback: got %v", got)
	}

	future := time.Now().UTC().Add(10 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(future, fallback); got < 5*time.Second || got > 12*time.Second {
		t.Fatalf("HTTP-date future: got %v, expected ~10s", got)
	}

	farFuture := time.Now().UTC().Add(5 * time.Minute).Format(http.TimeFormat)
	if got := parseRetryAfter(farFuture, fallback); got != maxRetryAfterDelay {
		t.Fatalf("HTTP-date far future: got %v, want %v", got, maxRetryAfterDelay)
	}

	past := time.Now().UTC().Add(-10 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(past, fallback); got != 0 {
		t.Fatalf("HTTP-date past: got %v, want 0", got)
	}
}

func TestGetRetries429And5xxAndStopsOn401(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/search":
			switch calls.Add(1) {
			case 1:
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			case 2:
				w.WriteHeader(http.StatusBadGateway)
				return
			case 3:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "one", "filename": "GX.MP4", "file_size": 4, "created_at": "2026-01-01T00:00:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/user":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient("token", WithBaseURL(server.URL))
	client.retryBase = time.Millisecond

	items, err := client.ListAll(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || calls.Load() != 4 {
		t.Fatalf("unexpected listing: %d items, %d calls", len(items), calls.Load())
	}

	if _, err := client.Validate(context.Background()); !errors.Is(err, ErrAuth) {
		t.Fatalf("expected ErrAuth on 401, got %v", err)
	}
}

func TestStreamSourceZIPRetriesTransientBeforeWritingAndRedactsToken(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempts.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate limited"))
			return
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("temporary failure"))
			return
		default:
			_, _ = w.Write([]byte("zip-bytes"))
		}
	}))
	defer server.Close()

	client := NewClient("secret token==", WithBaseURL(server.URL))
	client.retryBase = time.Millisecond

	var dst bytes.Buffer
	n, err := client.StreamSourceZIP(context.Background(), "item-1", &dst)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len("zip-bytes")) || dst.String() != "zip-bytes" {
		t.Fatalf("transient response body leaked into dst: n=%d got=%q", n, dst.String())
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}

	// Verify SafeError redacts raw and query-escaped secrets.
	secret := "secret token=="
	leaked := errors.New("GET https://api.gopro.com/media/x/zip/source?access_token=secret+token%3D%3D raw=" + secret)
	safe := SafeError(leaked, secret)
	if strings.Contains(safe, secret) || strings.Contains(safe, "secret+token") {
		t.Fatalf("token leaked in SafeError: %q", safe)
	}
}

func TestFullRecordsStopsFastOnAuthError(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	items := make([]MediaItem, 20)
	for i := range items {
		items[i] = MediaItem{ID: "item-" + string(rune('a'+i)), Raw: map[string]any{"id": "x"}}
	}
	client := NewClient("token", WithBaseURL(server.URL))
	_, err := client.FullRecords(context.Background(), items, 1)
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("expected ErrAuth, got %v", err)
	}
	if got := calls.Load(); got > 2 {
		t.Fatalf("FullRecords did not stop fast on ErrAuth: made %d calls for 20 items", got)
	}
}

func TestFullRecordsCancellationDoesNotEmbedError(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "ok"})
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	client := NewClient("token", WithBaseURL(server.URL))
	items := []MediaItem{
		{ID: "one", Raw: map[string]any{"id": "one"}},
		{ID: "two", Raw: map[string]any{"id": "two"}},
	}

	done := make(chan error, 1)
	var records map[string]map[string]any
	go func() {
		var err error
		records, err = client.FullRecords(ctx, items, 1)
		done <- err
	}()

	<-started
	cancel()

	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("canceled FullRecords should not return records with _full_record_error: %+v", records)
	}
}

func TestFullRecordsPerItemErrorRetainsOtherItems(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/media/good" {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "good", "extra": true})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := NewClient("token", WithBaseURL(server.URL))
	items := []MediaItem{
		{ID: "good", Raw: map[string]any{"id": "good"}},
		{ID: "missing", Raw: map[string]any{"id": "missing"}},
	}
	full, err := client.FullRecords(context.Background(), items, 2)
	if err != nil {
		t.Fatal(err)
	}
	if full["good"]["extra"] != true {
		t.Fatalf("good record missing extra field: %+v", full["good"])
	}
	if _, ok := full["missing"]["_full_record_error"]; !ok {
		t.Fatalf("missing record should have _full_record_error: %+v", full["missing"])
	}
}

func TestProfileUserID(t *testing.T) {
	t.Parallel()
	if got := ProfileUserID(map[string]any{"user": map[string]any{"id": "nested"}}); got != "nested" {
		t.Fatalf("got %q", got)
	}
	if got := ProfileUserID(map[string]any{"user_id": "uid"}); got != "uid" {
		t.Fatalf("got %q", got)
	}
	if got := ProfileUserID(map[string]any{}); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}
