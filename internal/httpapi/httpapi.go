// Package httpapi provides bounded JSON reads without including credentials or remote bodies in errors.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

func New(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Get reads JSON, retrying 429 and 5xx responses up to three attempts.
func Get(ctx context.Context, client *http.Client, endpoint string, header http.Header, target any) error {
	return do(ctx, client, http.MethodGet, endpoint, header, nil, target, 3)
}

// Send writes JSON (body may be nil) without retries; any 2xx is success and target may be nil.
func Send(ctx context.Context, client *http.Client, method, endpoint string, header http.Header, body, target any) error {
	return do(ctx, client, method, endpoint, header, body, target, 1)
}

func do(ctx context.Context, client *http.Client, method, endpoint string, header http.Header, body, target any, attempts int) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encode %s body", method)
		}
	}

	for attempt := range attempts {
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}

		req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
		if err != nil {
			return fmt.Errorf("create %s request", method)
		}

		for k, v := range header {
			req.Header[http.CanonicalHeaderKey(k)] = v
		}

		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			return fmt.Errorf("%s request failed (network error or timeout)", method)
		}

		retry := res.StatusCode == 429 || res.StatusCode >= 500
		if retry && attempt < attempts-1 {
			delay := time.Duration(attempt+1) * time.Second
			if ms, e := strconv.Atoi(res.Header.Get("X-Rate-Limit-Time-Reset-Ms")); e == nil && ms >= 0 {
				delay = time.Duration(ms) * time.Millisecond
			} else if n, e := strconv.Atoi(res.Header.Get("Retry-After")); e == nil && n >= 0 {
				delay = time.Duration(n) * time.Second
			} else if date, e := http.ParseTime(res.Header.Get("Retry-After")); e == nil {
				delay = time.Until(date)
			}

			res.Body.Close()
			if delay < 0 {
				delay = 0
			}

			if delay > 30*time.Second {
				return fmt.Errorf("%s HTTP %d: retry delay exceeds 30 seconds; try later", method, res.StatusCode)
			}

			timer := time.NewTimer(delay)

			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}

			continue
		}

		if res.StatusCode < 200 || res.StatusCode > 299 {
			res.Body.Close()

			return fmt.Errorf("%s HTTP %d (check credentials, permissions and endpoint configuration)", method, res.StatusCode)
		}

		data, err := io.ReadAll(io.LimitReader(res.Body, 20_000_001))
		res.Body.Close()
		if err != nil {
			return fmt.Errorf("read %s response", method)
		}

		if len(data) > 20_000_000 {
			return fmt.Errorf("%s response exceeds 20 MB; reduce page size", method)
		}

		if target == nil {
			return nil
		}

		if err = json.Unmarshal(data, target); err != nil {
			return fmt.Errorf("invalid JSON in %s response", method)
		}

		return nil
	}

	return fmt.Errorf("%s retries exhausted", method)
}
