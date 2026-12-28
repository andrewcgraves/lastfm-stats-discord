// Package listenbrainz is a small, defensive client for the read-only parts of
// the ListenBrainz API that the bot uses. Every request has a timeout, is rate
// limited, and is retried on network errors, 5xx and 429 responses.
package listenbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
)

const (
	defaultBaseURL = "https://api.listenbrainz.org/1/"
	// ListenBrainz asks clients to make no more than one call per second.
	minRequestGap = time.Second
	maxAttempts   = 4
	pageSize      = 1000 // the maximum ListenBrainz allows per page
	maxPages      = 25
	// maxRateLimitWait bounds how long a 429's X-RateLimit-Reset-In can hold
	// up a retry.
	maxRateLimitWait = time.Minute
)

// Client talks to the ListenBrainz API. It implements listens.Source.
type Client struct {
	token   string
	baseURL string
	http    *http.Client
	backoff func(attempt int) time.Duration
	sleep   func(ctx context.Context, d time.Duration) error
	gap     time.Duration
	page    int // listens per request

	mu   sync.Mutex
	next time.Time
}

var _ listens.Source = (*Client)(nil)

// New returns a client. token is optional: reads need no authentication, but
// a user token raises the rate limits.
func New(token string) *Client {
	return &Client{
		token:   token,
		baseURL: defaultBaseURL,
		http:    &http.Client{Timeout: 20 * time.Second},
		backoff: func(attempt int) time.Duration { return time.Duration(1<<attempt) * time.Second },
		sleep:   sleepCtx,
		gap:     minRequestGap,
		page:    pageSize,
	}
}

// Lookup checks that user exists. ListenBrainz exposes no canonical spelling,
// so the name is returned as given.
func (c *Client) Lookup(ctx context.Context, user string) (string, error) {
	var resp struct{}
	if err := c.call(ctx, "user/"+url.PathEscape(user)+"/listen-count", nil, &resp); err != nil {
		return "", err
	}
	return user, nil
}

type listensResponse struct {
	Payload struct {
		Listens []struct {
			ListenedAt    int64 `json:"listened_at"`
			TrackMetadata struct {
				ArtistName string `json:"artist_name"`
				TrackName  string `json:"track_name"`
			} `json:"track_metadata"`
		} `json:"listens"`
	} `json:"payload"`
}

// Listens returns every listen in [from, to].
//
// The API's min_ts and max_ts are exclusive and results come newest first, so
// the window is widened by a second on each side and paged backwards from to.
// A full page may end partway through a second, so its oldest second is left
// for the next page to return whole.
func (c *Client) Listens(ctx context.Context, user string, from, to time.Time) ([]listens.Listen, error) {
	path := "user/" + url.PathEscape(user) + "/listens"
	minTS, maxTS := from.Unix()-1, to.Unix()+1
	var out []listens.Listen
	for page := 0; page < maxPages && maxTS > minTS+1; page++ {
		params := url.Values{
			"min_ts": {strconv.FormatInt(minTS, 10)},
			"max_ts": {strconv.FormatInt(maxTS, 10)},
			"count":  {strconv.Itoa(c.page)},
		}
		var resp listensResponse
		if err := c.call(ctx, path, params, &resp); err != nil {
			return nil, err
		}
		got := resp.Payload.Listens
		oldest, newest := maxTS, minTS
		for _, l := range got {
			oldest, newest = min(oldest, l.ListenedAt), max(newest, l.ListenedAt)
		}
		last := len(got) < c.page
		// A page that is all one second cannot be split further, so it is kept.
		refetch := !last && newest > oldest
		for _, l := range got {
			at := time.Unix(l.ListenedAt, 0)
			if at.Before(from) || at.After(to) || (refetch && l.ListenedAt == oldest) {
				continue
			}
			out = append(out, listens.Listen{At: at, Track: l.TrackMetadata.TrackName, Artist: l.TrackMetadata.ArtistName})
		}
		if last {
			break
		}
		maxTS = oldest
		if refetch {
			maxTS++
		}
	}
	return out, nil
}

// call performs one GET with retries and decodes the JSON body into out.
func (c *Client) call(ctx context.Context, path string, params url.Values, out any) error {
	var lastErr error
	var wait time.Duration
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if wait <= 0 {
				wait = c.backoff(attempt)
			}
			if err := c.sleep(ctx, wait); err != nil {
				return errors.Join(err, lastErr)
			}
		}
		var retry bool
		var err error
		retry, wait, err = c.do(ctx, path, params, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			break
		}
	}
	return fmt.Errorf("listenbrainz %s: %w", path, lastErr)
}

// do performs one request. wait is how long the server asked us to back off.
func (c *Client) do(ctx context.Context, path string, params url.Values, out any) (retry bool, wait time.Duration, err error) {
	ctx, end := trace.Start(ctx, "listenbrainz "+path[strings.LastIndex(path, "/")+1:])
	defer func() { end(err) }()
	if err := c.wait(ctx); err != nil {
		return false, 0, err
	}

	u := c.baseURL + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("User-Agent", "lastfm-stats-discord/2 (+https://github.com/andrewcgraves/lastfm-stats-discord)")
	if c.token != "" {
		req.Header.Set("Authorization", "Token "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return true, 0, err // network errors and timeouts are worth retrying
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return true, 0, fmt.Errorf("reading response: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return false, 0, errors.Join(listens.ErrUserNotFound, statusError(resp, body))
	case resp.StatusCode == http.StatusTooManyRequests:
		return true, resetIn(resp), statusError(resp, body)
	case resp.StatusCode >= 500:
		return true, 0, statusError(resp, body)
	default:
		return false, 0, statusError(resp, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		// Proxies occasionally serve truncated or HTML error pages.
		return true, 0, fmt.Errorf("decoding response: %w", err)
	}
	return false, 0, nil
}

// statusError describes a non-200 response, including the API's own message
// when the body carries one.
func statusError(resp *http.Response, body []byte) error {
	var apiErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != "" {
		return fmt.Errorf("HTTP status %s: %s", resp.Status, apiErr.Error)
	}
	return fmt.Errorf("HTTP status %s", resp.Status)
}

// resetIn reads X-RateLimit-Reset-In (seconds), bounded by maxRateLimitWait.
func resetIn(resp *http.Response) time.Duration {
	n, err := strconv.ParseFloat(resp.Header.Get("X-RateLimit-Reset-In"), 64)
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n*float64(time.Second)), maxRateLimitWait)
}

// wait enforces a minimum gap between requests across all goroutines.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	start := c.next
	if start.Before(now) {
		start = now
	}
	c.next = start.Add(c.gap)
	c.mu.Unlock()
	return sleepCtx(ctx, time.Until(start))
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
