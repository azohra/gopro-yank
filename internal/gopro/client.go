package gopro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultAPIBase is the GoPro cloud media API base URL.
	DefaultAPIBase = "https://api.gopro.com"

	maxHTTPRetries     = 5
	maxRetryAfterDelay = 60 * time.Second
	copyBufferSize     = 256 * 1024
)

// ErrAuth signals that GoPro rejected the saved access token.
var ErrAuth = errors.New("GoPro authentication failed")

// StatusError represents an unexpected non-2xx HTTP status returned by GoPro.
type StatusError struct {
	StatusCode int
	Message    string
}

func (e *StatusError) Error() string { return e.Message }

var copyBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, copyBufferSize)
		return &buf
	},
}

// MediaItem represents one item returned by GoPro's cloud media library API.
type MediaItem struct {
	ID         string         `json:"id"`
	Filename   string         `json:"filename,omitempty"`
	FileSize   int64          `json:"file_size,omitempty"`
	CreatedAt  string         `json:"created_at,omitempty"`
	CapturedAt string         `json:"captured_at,omitempty"`
	MediaType  string         `json:"type,omitempty"`
	Raw        map[string]any `json:"-"`
}

// Client talks to GoPro's cloud media API using an access token cookie.
type Client struct {
	Token     string
	BaseURL   string
	HTTP      *http.Client
	retryBase time.Duration
}

// Option customizes a Client created by NewClient.
type Option func(*Client)

// WithBaseURL overrides the API base URL.
func WithBaseURL(rawURL string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/"); trimmed != "" {
			c.BaseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the HTTP client used for API requests.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) {
		if httpClient != nil {
			c.HTTP = httpClient
		}
	}
}

// NewClient constructs a GoPro API client with sensible transport timeouts.
func NewClient(token string, opts ...Option) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 32
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.ResponseHeaderTimeout = 2 * time.Minute

	client := &Client{
		Token:     token,
		BaseURL:   DefaultAPIBase,
		HTTP:      &http.Client{Transport: transport},
		retryBase: time.Second,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(client)
		}
	}
	return client
}

// Connect creates a client, validates the access token, and resolves the account user ID.
func Connect(ctx context.Context, token, userID string, opts ...Option) (*Client, string, error) {
	client := NewClient(token, opts...)
	profile, err := client.Validate(ctx)
	if err != nil {
		return nil, "", err
	}
	if userID == "" {
		userID = ProfileUserID(profile)
	}
	if userID == "" {
		return nil, "", errors.New("GoPro accepted the login but did not identify the account")
	}
	return client, userID, nil
}

func (c *Client) request(ctx context.Context, method, endpoint string, query url.Values) (*http.Response, error) {
	address := strings.TrimRight(c.BaseURL, "/") + endpoint
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.gopro.jk.media+json; version=2.0.0")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.AddCookie(&http.Cookie{Name: "gp_access_token", Value: c.Token})
	return c.HTTP.Do(req)
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func parseRetryAfter(header string, fallback time.Duration) time.Duration {
	delay := fallback
	trimmed := strings.TrimSpace(header)
	if trimmed != "" {
		if seconds, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(seconds) && !math.IsInf(seconds, 0) {
			delay = time.Duration(seconds * float64(time.Second))
		} else if when, err := http.ParseTime(trimmed); err == nil {
			delay = time.Until(when)
		}
	}
	if delay < 0 {
		return 0
	}
	if delay > maxRetryAfterDelay {
		return maxRetryAfterDelay
	}
	return delay
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) retryDelay(attempt int, retryAfterHeader string) time.Duration {
	base := c.retryBase
	if base <= 0 {
		base = time.Second
	}
	fallback := time.Duration(1<<attempt) * base
	return parseRetryAfter(retryAfterHeader, fallback)
}

func (c *Client) getWithRetry(ctx context.Context, endpoint string, query url.Values) (*http.Response, error) {
	var lastStatus int
	for attempt := range maxHTTPRetries {
		response, err := c.request(ctx, http.MethodGet, endpoint, query)
		if err != nil {
			return nil, err
		}
		if response.StatusCode == http.StatusUnauthorized {
			_ = response.Body.Close()
			return nil, fmt.Errorf("%w: HTTP 401 on %s", ErrAuth, endpoint)
		}
		if !isRetryableStatus(response.StatusCode) {
			return response, nil
		}
		lastStatus = response.StatusCode
		retryAfter := response.Header.Get("Retry-After")
		_ = response.Body.Close()

		if attempt+1 >= maxHTTPRetries {
			break
		}
		if err := sleepContext(ctx, c.retryDelay(attempt, retryAfter)); err != nil {
			return nil, err
		}
	}
	if lastStatus == http.StatusTooManyRequests {
		return nil, errors.New("GoPro rate limit persisted after retries")
	}
	return nil, fmt.Errorf("HTTP %d from GoPro API after retries", lastStatus)
}

func decodeJSONResponse(response *http.Response, destination any) error {
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from GoPro API", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(destination); err != nil {
		return fmt.Errorf("decode GoPro response: %w", err)
	}
	return nil
}

// Validate checks the access token against GoPro and returns the user profile payload.
func (c *Client) Validate(ctx context.Context) (map[string]any, error) {
	response, err := c.getWithRetry(ctx, "/media/user", nil)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := decodeJSONResponse(response, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func int64Value(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int64:
		return typed
	case json.Number:
		result, _ := typed.Int64()
		return result
	case string:
		result, _ := strconv.ParseInt(typed, 10, 64)
		return result
	}
	return 0
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	if result, ok := value.(string); ok {
		return result
	}
	return fmt.Sprint(value)
}

// ProfileUserID extracts the GoPro user identifier from a /media/user payload.
func ProfileUserID(profile map[string]any) string {
	for _, key := range []string{"id", "user_id", "uuid"} {
		if value := stringValue(profile[key]); value != "" {
			return value
		}
	}
	if user, ok := profile["user"].(map[string]any); ok {
		return ProfileUserID(user)
	}
	return ""
}

func mediaFromRaw(raw map[string]any) (MediaItem, error) {
	id := stringValue(raw["id"])
	if id == "" {
		return MediaItem{}, errors.New("GoPro media record has no id")
	}
	captured := stringValue(raw["captured_at"])
	if captured == "" {
		captured = stringValue(raw["created_at"])
	}
	return MediaItem{
		ID:         id,
		Filename:   stringValue(raw["filename"]),
		FileSize:   int64Value(raw["file_size"]),
		CreatedAt:  stringValue(raw["created_at"]),
		CapturedAt: captured,
		MediaType:  stringValue(raw["type"]),
		Raw:        raw,
	}, nil
}

// ListAll pages through /media/search and returns deduplicated media items.
func (c *Client) ListAll(ctx context.Context, perPage int) ([]MediaItem, error) {
	if perPage < 1 || perPage > 100 {
		return nil, errors.New("per-page must be 1–100")
	}
	items := []MediaItem{}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		query := url.Values{
			"per_page": {strconv.Itoa(perPage)},
			"page":     {strconv.Itoa(page)},
			"fields":   {"camera_model,captured_at,content_title,content_type,created_at,filename,file_extension,file_size,height,id,item_count,orientation,ready_to_view,resolution,source_duration,type,width"},
		}
		response, err := c.getWithRetry(ctx, "/media/search", query)
		if err != nil {
			return nil, err
		}
		var body struct {
			Embedded struct {
				Media []map[string]any `json:"media"`
			} `json:"_embedded"`
			Pages struct {
				Total int `json:"total_pages"`
			} `json:"_pages"`
		}
		if err := decodeJSONResponse(response, &body); err != nil {
			return nil, err
		}
		for _, raw := range body.Embedded.Media {
			item, err := mediaFromRaw(raw)
			if err != nil {
				return nil, err
			}
			if !seen[item.ID] {
				seen[item.ID] = true
				items = append(items, item)
			}
		}
		if body.Pages.Total == 0 || page >= body.Pages.Total {
			return items, nil
		}
	}
}

// GetMedia fetches the full metadata record for one media ID.
func (c *Client) GetMedia(ctx context.Context, id string) (map[string]any, error) {
	response, err := c.getWithRetry(ctx, "/media/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := decodeJSONResponse(response, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// FullRecords concurrently fetches full metadata for each item.
// It stops immediately on authentication failure or context cancellation.
func (c *Client) FullRecords(ctx context.Context, items []MediaItem, concurrency int) (map[string]map[string]any, error) {
	if len(items) == 0 {
		return map[string]map[string]any{}, nil
	}
	if concurrency < 1 {
		concurrency = 1
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	result := make(map[string]map[string]any, len(items))
	var (
		mu      sync.Mutex
		authMu  sync.Mutex
		authErr error
		workers sync.WaitGroup
	)
	jobs := make(chan MediaItem)

	for range concurrency {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for item := range jobs {
				if runCtx.Err() != nil {
					return
				}
				full, err := c.GetMedia(runCtx, item.ID)
				if errors.Is(err, ErrAuth) {
					authMu.Lock()
					if authErr == nil {
						authErr = err
					}
					authMu.Unlock()
					cancel()
					return
				}
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || runCtx.Err() != nil {
						return
					}
					full = make(map[string]any, len(item.Raw)+1)
					for key, value := range item.Raw {
						full[key] = value
					}
					full["_full_record_error"] = err.Error()
				}
				mu.Lock()
				result[item.ID] = full
				mu.Unlock()
			}
		}()
	}

producer:
	for _, item := range items {
		select {
		case <-runCtx.Done():
			break producer
		case jobs <- item:
		}
	}
	close(jobs)
	workers.Wait()

	if authErr != nil {
		return result, authErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// StreamSourceZIP streams the source ZIP for one item to destination.
// Transient 429 and 5xx responses are retried before writing any bytes to destination.
func (c *Client) StreamSourceZIP(ctx context.Context, id string, destination io.Writer) (int64, error) {
	query := url.Values{"ids": {id}, "access_token": {c.Token}}
	var response *http.Response
	var lastStatus int

	for attempt := range maxHTTPRetries {
		resp, err := c.request(ctx, http.MethodGet, "/media/x/zip/source", query)
		if err != nil {
			return 0, err
		}
		if resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			return 0, fmt.Errorf("%w: HTTP 401 on source ZIP for %s", ErrAuth, id)
		}
		if isRetryableStatus(resp.StatusCode) {
			lastStatus = resp.StatusCode
			retryAfter := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()
			if attempt+1 >= maxHTTPRetries {
				break
			}
			if err := sleepContext(ctx, c.retryDelay(attempt, retryAfter)); err != nil {
				return 0, err
			}
			continue
		}
		response = resp
		break
	}

	if response == nil {
		if lastStatus == http.StatusTooManyRequests {
			return 0, fmt.Errorf("GoPro rate limit persisted on source ZIP for %s", id)
		}
		return 0, fmt.Errorf("HTTP %d from source ZIP endpoint for %s", lastStatus, id)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return 0, &StatusError{
			StatusCode: response.StatusCode,
			Message:    fmt.Errorf("HTTP %d from source ZIP endpoint for %s", response.StatusCode, id).Error(),
		}
	}

	bufPtr := copyBufferPool.Get().(*[]byte)
	defer copyBufferPool.Put(bufPtr)
	return io.CopyBuffer(destination, response.Body, *bufPtr)
}

// SafeError formats err while redacting raw and query-escaped occurrences of token.
func SafeError(err error, token string) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if token != "" {
		message = strings.ReplaceAll(message, token, "[redacted]")
		message = strings.ReplaceAll(message, url.QueryEscape(token), "[redacted]")
		message = strings.ReplaceAll(message, url.PathEscape(token), "[redacted]")
	}
	return message
}
