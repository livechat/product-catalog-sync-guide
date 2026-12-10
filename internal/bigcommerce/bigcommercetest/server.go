// Package bigcommercetest is a fake BigCommerce API for tests; production code must not import it.
package bigcommercetest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	Token     = "test-token"
	StoreHash = "abc123"
)

// Snapshot is the served data; tests mutate it through Server.Update.
type Snapshot struct {
	Store      map[string]any   `json:"store"`
	Categories []map[string]any `json:"categories"`
	Products   []map[string]any `json:"products"`
}

type Server struct {
	// PageSize, when > 0, caps the page size regardless of the requested limit.
	PageSize int
	// ChangeTotalOnPage2 makes the product listing report total+1 from page 2 on.
	ChangeTotalOnPage2 bool

	mu   sync.Mutex
	snap Snapshot
	reqs []*http.Request
	srv  *httptest.Server
}

// NewServer loads a snapshot file, starts the fake and closes it when the test ends.
func NewServer(t testing.TB, snapshotPath string) *Server {
	t.Helper()

	b, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{}
	if err := json.Unmarshal(b, &s.snap); err != nil {
		t.Fatal(err)
	}

	s.srv = httptest.NewServer(s)
	t.Cleanup(s.srv.Close)

	return s
}

func (s *Server) URL() string { return s.srv.URL }

// Update mutates the snapshot under the server lock.
func (s *Server) Update(f func(*Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.snap)
}

// Requests returns the requests received so far (method and URL are safe to read).
func (s *Server) Requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]*http.Request(nil), s.reqs...)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r)

	if r.Header.Get("X-Auth-Token") != Token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)

		return
	}

	prefix := "/stores/" + StoreHash
	if !strings.HasPrefix(r.URL.Path, prefix+"/") {
		http.NotFound(w, r)

		return
	}

	q := r.URL.Query()

	switch strings.TrimPrefix(r.URL.Path, prefix) {
	case "/v2/store":
		write(w, s.snap.Store)
	case "/v3/catalog/products":
		s.products(w, q.Get("id:in"), q.Get("page"), q.Get("limit"))
	case "/v3/catalog/trees/categories":
		var out []map[string]any

		want := ids(q.Get("category_id:in"))
		for _, c := range s.snap.Categories {
			if want == nil || want[int(c["category_id"].(float64))] {
				out = append(out, c)
			}
		}

		write(w, map[string]any{"data": out})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) products(w http.ResponseWriter, idIn, pageS, limitS string) {
	want := ids(idIn)

	var all []map[string]any

	for _, p := range s.snap.Products {
		if want == nil || want[int(p["id"].(float64))] {
			all = append(all, p)
		}
	}

	limit, _ := strconv.Atoi(limitS)
	if limit <= 0 || limit > 250 {
		limit = 250
	}

	if s.PageSize > 0 {
		limit = s.PageSize
	}

	page, _ := strconv.Atoi(pageS)
	if page < 1 {
		page = 1
	}

	pages := (len(all) + limit - 1) / limit
	lo, hi := min((page-1)*limit, len(all)), min(page*limit, len(all))
	total := len(all)

	if s.ChangeTotalOnPage2 && page >= 2 {
		total++
	}

	write(w, map[string]any{"data": all[lo:hi], "meta": map[string]any{"pagination": map[string]any{
		"total": total, "count": hi - lo, "per_page": limit, "current_page": page, "total_pages": pages,
	}}})
}

func ids(csv string) map[int]bool {
	if csv == "" {
		return nil
	}

	m := map[int]bool{}

	for _, f := range strings.Split(csv, ",") {
		n, _ := strconv.Atoi(f)
		m[n] = true
	}

	return m
}

func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
