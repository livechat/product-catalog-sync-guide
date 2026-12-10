package textapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testUUID = "123e4567-e89b-12d3-a456-426614174000"

func TestCatalogID(t *testing.T) {
	tests := []struct {
		name, body, id string
		found, wantErr bool
	}{
		{"empty", `[]`, "", false, false},
		{"first", `[{"id":"` + testUUID + `"},{"id":"x"}]`, testUUID, true, false},
		{"invalid", `[{"id":"x"}]`, "", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/catalogs" || r.Header.Get("Authorization") != "Basic secret" {
					t.Errorf("bad request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
				}
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			c := &Client{BaseURL: srv.URL, Auth: "secret", HTTP: srv.Client()}
			id, found, err := c.CatalogID(context.Background())
			if (err != nil) != tt.wantErr || id != tt.id || found != tt.found {
				t.Fatalf("got %q %v %v", id, found, err)
			}
		})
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
	_, err := c.Upload(context.Background(), []byte(`[]`))
	if err == nil || err.Error() != "upload outcome unknown (network error or timeout); check the import job or catalog in Text" {
		t.Fatalf("err = %v", err)
	}
}
