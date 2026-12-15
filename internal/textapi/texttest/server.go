// Package texttest is a fake Text catalog API for tests; production code must not import it.
package texttest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
)

const (
	// Auth is the textapi.Client.Auth value the fake accepts ("Basic " + Auth).
	Auth = "dGVzdDp0ZXN0"
	// DefaultCatalogID is the catalog NewServer reports from GET /v1/catalogs.
	DefaultCatalogID = "11111111-1111-4111-8111-111111111111"
)

type Server struct {
	// CatalogID is listed by GET /v1/catalogs; empty means no catalog ([]) until POST /v1/catalogs creates DefaultCatalogID.
	CatalogID string
	// Status and FailedCount are the outcome every import job reports.
	Status      string
	FailedCount int
	// FailDelete makes DELETE of these product IDs answer 500 without deleting them.
	FailDelete map[string]bool

	mu       sync.Mutex
	created  int
	uploads  [][]catalog.Product
	deleted  []string
	requests int
	srv      *httptest.Server
}

// NewServer starts a fake with a catalog and jobs that finish "done" with no failures.
func NewServer(t testing.TB) *Server {
	t.Helper()

	s := &Server{CatalogID: DefaultCatalogID, Status: "done"}
	s.srv = httptest.NewServer(s)
	t.Cleanup(s.srv.Close)

	return s
}

func (s *Server) URL() string { return s.srv.URL }

// Uploads returns the decoded product files received so far, in order.
func (s *Server) Uploads() [][]catalog.Product {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([][]catalog.Product(nil), s.uploads...)
}

// Created returns the number of POST /v1/catalogs calls so far.
func (s *Server) Created() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.created
}

// Deleted returns the product IDs deleted so far, in order.
func (s *Server) Deleted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.deleted...)
}

// RequestCount returns the number of requests received, including rejected ones.
func (s *Server) RequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.requests
}

func jobID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++

	if r.Header.Get("Authorization") != "Basic "+Auth {
		http.Error(w, "unauthorized", http.StatusUnauthorized)

		return
	}

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/v1/catalogs":
		out := []map[string]string{}
		if s.CatalogID != "" {
			out = append(out, map[string]string{"id": s.CatalogID})
		}

		write(w, http.StatusOK, out)
	case r.Method == http.MethodPost && path == "/v1/catalogs":
		s.created++
		s.CatalogID = DefaultCatalogID
		write(w, http.StatusCreated, map[string]string{"catalog_id": s.CatalogID})
	case r.Method == http.MethodPost && s.CatalogID != "" && path == "/v1/catalogs/"+s.CatalogID+"/imports":
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)

			return
		}
		defer f.Close()

		var products []catalog.Product
		if err := json.NewDecoder(f).Decode(&products); err != nil {
			http.Error(w, "bad file", http.StatusBadRequest)

			return
		}

		s.uploads = append(s.uploads, products)
		write(w, http.StatusAccepted, map[string]string{"job_id": jobID(len(s.uploads))})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v1/catalogs/imports/"):
		id := strings.TrimPrefix(path, "/v1/catalogs/imports/")
		for n, products := range s.uploads {
			if jobID(n+1) == id {
				total := len(products)
				write(w, http.StatusOK, map[string]any{
					"job_id": id, "status": s.Status, "total": total,
					"indexed_count": max(total-s.FailedCount, 0), "failed_count": s.FailedCount, "skipped_count": 0,
				})

				return
			}
		}

		http.NotFound(w, r)
	case r.Method == http.MethodDelete && s.CatalogID != "" && strings.HasPrefix(path, "/v1/catalogs/"+s.CatalogID+"/products/"):
		id := strings.TrimPrefix(path, "/v1/catalogs/"+s.CatalogID+"/products/")
		if s.FailDelete[id] {
			http.Error(w, "delete failed", http.StatusInternalServerError)

			return
		}

		s.deleted = append(s.deleted, id)
		write(w, http.StatusOK, map[string]bool{"success": true})
	default:
		http.NotFound(w, r)
	}
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
