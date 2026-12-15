package textapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testUUID = "123e4567-e89b-12d3-a456-426614174000"

func TestCatalog(t *testing.T) {
	const created = "223e4567-e89b-12d3-a456-426614174000"
	tests := []struct {
		name, pinned, list, id string
		create, found, wantErr bool
		wantCreate             bool
	}{
		{name: "pinned skips listing", pinned: testUUID, list: "unused", id: testUUID, found: true},
		{name: "pinned invalid", pinned: "x", list: "unused", wantErr: true},
		{name: "one catalog", list: `[{"id":"` + testUUID + `"}]`, create: true, id: testUUID, found: true},
		{name: "several catalogs", list: `[{"id":"` + testUUID + `"},{"id":"` + created + `"}]`, create: true, wantErr: true},
		{name: "none, no create", list: `[]`},
		{name: "none, create", list: `[]`, create: true, id: created, found: true, wantCreate: true},
		{name: "invalid listed id", list: `[{"id":"x"}]`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			creates := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/catalogs" || r.Header.Get("Authorization") != "Basic secret" || tt.pinned != "" {
					t.Errorf("unexpected request %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
				}
				if r.Method == http.MethodPost {
					creates++
					w.WriteHeader(http.StatusCreated)
					w.Write([]byte(`{"catalog_id":"` + created + `"}`))
					return
				}
				w.Write([]byte(tt.list))
			}))
			defer srv.Close()

			c := &Client{BaseURL: srv.URL, Auth: "secret", CatalogID: tt.pinned, HTTP: srv.Client()}
			id, found, err := c.Catalog(context.Background(), tt.create)
			if (err != nil) != tt.wantErr || id != tt.id || found != tt.found || (creates == 1) != tt.wantCreate {
				t.Fatalf("got %q %v %v, creates=%d", id, found, err, creates)
			}
		})
	}
}

func TestUploadPostsToCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/catalogs/"+testUUID+"/imports" {
			t.Errorf("bad request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"job_id":"` + testUUID + `"}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Auth: "secret", HTTP: srv.Client()}
	if id, err := c.Upload(context.Background(), testUUID, []byte(`[]`)); err != nil || id != testUUID {
		t.Fatalf("got %q %v", id, err)
	}

	if _, err := c.Upload(context.Background(), "bad", []byte(`[]`)); err == nil {
		t.Fatal("expected error on invalid catalog ID")
	}
}

func TestDeleteProduct(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete ||
			r.URL.EscapedPath() != "/v1/catalogs/"+testUUID+"/products/bigcommerce-product-7" ||
			r.Header.Get("Authorization") != "Basic secret" {
			t.Errorf("bad request %s %s", r.Method, r.URL.EscapedPath())
		}
		w.WriteHeader(status)
		w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Auth: "secret", HTTP: srv.Client()}
	if err := c.DeleteProduct(context.Background(), testUUID, "bigcommerce-product-7"); err != nil {
		t.Fatal(err)
	}

	status = http.StatusNotFound
	if err := c.DeleteProduct(context.Background(), testUUID, "bigcommerce-product-7"); err == nil {
		t.Fatal("expected error on 404")
	}

	if err := c.DeleteProduct(context.Background(), "bad", "p"); err == nil {
		t.Fatal("expected error on invalid catalog ID")
	}
}

func TestUploadNetworkErrorIsNeutral(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	c := &Client{BaseURL: srv.URL, Auth: "secret", HTTP: http.DefaultClient}
	_, err := c.Upload(context.Background(), testUUID, []byte(`[]`))
	if err == nil || err.Error() != "upload outcome unknown (network error or timeout); check the import job or catalog in Text" {
		t.Fatalf("err = %v", err)
	}
}
