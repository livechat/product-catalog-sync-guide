package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadRetriesRateLimitAndDecodes(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)

			return
		}

		w.Write([]byte(`{"ok":true}`))
	}))
	defer s.Close()

	var result struct {
		OK bool `json:"ok"`
	}
	if err := Get(context.Background(), New(time.Second), s.URL, http.Header{"Authorization": {"Basic test"}}, &result); err != nil {
		t.Fatal(err)
	}

	if calls != 2 || !result.OK {
		t.Fatalf("calls=%d result=%+v", calls, result)
	}
}

func TestDoesNotFollowRedirects(t *testing.T) {
	leaked := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = true
	}))
	defer target.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, 302)
	}))
	defer s.Close()

	var result any
	if err := Get(context.Background(), New(time.Second), s.URL, http.Header{"Authorization": {"Bearer secret"}}, &result); err == nil {
		t.Fatal("redirect accepted")
	}

	if leaked {
		t.Fatal("redirect followed")
	}
}

func TestResponseTimeout(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer s.Close()

	var result any
	if err := Get(context.Background(), New(20*time.Millisecond), s.URL, http.Header{"Authorization": {"Bearer synthetic"}}, &result); err == nil {
		t.Fatal("hanging dependency did not time out")
	}
}

func TestGetSendsHeaders(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "tok" {
			w.WriteHeader(401)

			return
		}

		w.Write([]byte(`{}`))
	}))
	defer s.Close()

	var result any
	if err := Get(context.Background(), New(time.Second), s.URL, http.Header{"X-Auth-Token": {"tok"}}, &result); err != nil {
		t.Fatal(err)
	}
}

func TestRetryUsesRateLimitResetMs(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("X-Rate-Limit-Time-Reset-Ms", "10")
			w.WriteHeader(429)

			return
		}

		w.Write([]byte(`{}`))
	}))
	defer s.Close()

	start := time.Now()

	var result any
	if err := Get(context.Background(), New(time.Second), s.URL, nil, &result); err != nil {
		t.Fatal(err)
	}

	if calls != 2 || time.Since(start) > time.Second {
		t.Fatalf("calls=%d elapsed=%s", calls, time.Since(start))
	}
}

func TestSendJSON(t *testing.T) {
	status := 200
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++

		var got map[string]bool
		if r.Method != http.MethodPut || r.Header.Get("Content-Type") != "application/json" ||
			json.NewDecoder(r.Body).Decode(&got) != nil || !got["is_active"] {
			w.WriteHeader(400)

			return
		}

		w.WriteHeader(status)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer s.Close()

	var result struct {
		OK bool `json:"ok"`
	}
	if err := Send(context.Background(), New(time.Second), http.MethodPut, s.URL, nil, map[string]bool{"is_active": true}, &result); err != nil || !result.OK {
		t.Fatalf("err=%v result=%+v", err, result)
	}

	status, calls = 500, 0
	err := Send(context.Background(), New(time.Second), http.MethodPut, s.URL, nil, map[string]bool{"is_active": true}, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
