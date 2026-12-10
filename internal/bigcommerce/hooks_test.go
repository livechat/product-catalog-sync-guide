package bigcommerce

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestRegisterWebhooks(t *testing.T) {
	const dest, secret = "https://svc.example/hook", "s3cret"

	var (
		mu    sync.Mutex
		puts  []map[string]any
		posts []map[string]any
		paths []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		if r.Header.Get("X-Auth-Token") != "tok" {
			t.Errorf("missing token on %s %s", r.Method, r.URL.Path)
		}

		if r.Method == http.MethodGet {
			if r.URL.Path != "/stores/h/v3/hooks" {
				t.Errorf("GET path %s", r.URL.Path)
			}

			_, _ = w.Write([]byte(`{"data":[
{"id":7,"scope":"store/product/updated","destination":"` + dest + `","is_active":false},
{"id":8,"scope":"store/product/deleted","destination":"https://other.example","is_active":true}]}`))

			return
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		paths = append(paths, r.Method+" "+r.URL.Path)

		if r.Method == http.MethodPut {
			puts = append(puts, body)
		} else {
			posts = append(posts, body)
		}

		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, StoreHash: "h", Token: "tok", HTTP: srv.Client()}

	res, err := c.RegisterWebhooks(context.Background(), dest, secret)
	if err != nil {
		t.Fatal(err)
	}

	if len(puts) != 1 || puts[0]["is_active"] != true || puts[0]["headers"].(map[string]any)["X-Webhook-Secret"] != secret {
		t.Errorf("puts = %v", puts)
	}

	if len(posts) != 4 {
		t.Fatalf("posts = %d, want 4", len(posts))
	}

	for _, p := range posts {
		if p["destination"] != dest || p["is_active"] != true || p["headers"].(map[string]any)["X-Webhook-Secret"] != secret {
			t.Errorf("bad post %v", p)
		}
	}

	if !strings.Contains(strings.Join(paths, ";"), "PUT /stores/h/v3/hooks/7") {
		t.Errorf("paths = %v", paths)
	}

	var other, created, updated int
	for _, r := range res {
		switch r.Action {
		case "other-destination":
			other++
			if r.Scope != "store/product/deleted" {
				t.Errorf("other scope %s", r.Scope)
			}
		case "created":
			created++
		case "updated":
			updated++
		}
	}

	if other != 1 || created != 4 || updated != 1 {
		t.Errorf("results = %+v", res)
	}
}

func TestRegisterWebhooksErrorHidesSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"data":[]}`))

			return
		}

		http.Error(w, "nope", http.StatusBadRequest)
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, StoreHash: "h", Token: "tok", HTTP: srv.Client()}

	_, err := c.RegisterWebhooks(context.Background(), "https://d", "s3cret")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
}

func TestRegisterWebhooksPaginates(t *testing.T) {
	const dest = "https://svc.example/hook"

	var puts, posts []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("limit") != "250" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}

			if r.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`{"data":[{"id":7,"scope":"store/product/updated","destination":"` + dest + `"}],"meta":{"pagination":{"total_pages":2}}}`))

				return
			}

			_, _ = w.Write([]byte(`{"data":[{"id":8,"scope":"store/product/deleted","destination":"https://other.example"}],"meta":{"pagination":{"total_pages":2}}}`))
		case http.MethodPut:
			puts = append(puts, r.URL.Path)
		default:
			var b struct{ Scope string }

			_ = json.NewDecoder(r.Body).Decode(&b)
			posts = append(posts, b.Scope)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, StoreHash: "h", Token: "tok", HTTP: srv.Client()}
	if _, err := c.RegisterWebhooks(context.Background(), dest, "s"); err != nil {
		t.Fatal(err)
	}

	if len(puts) != 1 || puts[0] != "/stores/h/v3/hooks/7" {
		t.Errorf("puts = %v", puts)
	}

	for _, s := range posts {
		if s == "store/product/updated" {
			t.Errorf("duplicate POST for %s", s)
		}
	}
}
