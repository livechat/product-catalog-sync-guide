package bigcommerce

import (
	"context"
	"flag"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce/bigcommercetest"
	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
)

var update = flag.Bool("update", false, "rewrite the golden file")

const snapshot = "../../testdata/bigcommerce-snapshot.json"

func newClient(t *testing.T) (*Client, *bigcommercetest.Server) {
	s := bigcommercetest.NewServer(t, snapshot)

	return &Client{BaseURL: s.URL(), StoreHash: bigcommercetest.StoreHash, Token: bigcommercetest.Token, HTTP: http.DefaultClient}, s
}

func TestListPagesAll(t *testing.T) {
	c, s := newClient(t)
	s.PageSize = 3

	got, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 7 || got[0].ID != 101 || got[6].ID != 107 {
		t.Fatalf("got %+v", got)
	}

	if got[4].Visible || got[5].Availability != "disabled" || !got[0].Visible {
		t.Fatalf("visibility/availability: %+v", got)
	}

	if got[2].InventoryLevel != 10 {
		t.Fatalf("inventory level %+v", got[2])
	}

	if want := time.Date(2025, 1, 15, 0, 3, 17, 0, time.UTC); !got[0].Modified.Equal(want) {
		t.Fatalf("modified %v", got[0].Modified)
	}

	for _, r := range s.Requests() {
		if f := r.URL.Query().Get("include_fields"); f != "id,is_visible,availability,date_modified,inventory_level" {
			t.Fatalf("listing request %s include_fields=%q", r.URL, f)
		}
	}
}

func TestListFailsOnChangedTotal(t *testing.T) {
	c, s := newClient(t)
	s.PageSize = 3
	s.ChangeTotalOnPage2 = true

	if _, err := c.List(context.Background()); err == nil {
		t.Fatal("changed total accepted")
	}
}

func TestFetchMapsGolden(t *testing.T) {
	c, _ := newClient(t)

	products, invalid, err := c.Fetch(context.Background(), []int{101, 102, 103, 104, 106, 107, 999})
	if err != nil {
		t.Fatal(err)
	}

	if len(invalid) != 1 || invalid[0].ProductID != ProductID(107) || !strings.Contains(invalid[0].Reason, "images") {
		t.Fatalf("invalid %+v", invalid)
	}

	got, err := catalog.Encode(products)
	if err != nil {
		t.Fatal(err)
	}

	const golden = "../../testdata/bigcommerce-products.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(string(want)) != string(got) {
		t.Fatalf("golden mismatch:\n%s", got)
	}
}

func TestFetchBatchesAndReadsStoreOnce(t *testing.T) {
	c, s := newClient(t)
	ids := make([]int, 120)
	for i := range ids {
		ids[i] = 1000 + i
	}

	if _, _, err := c.Fetch(context.Background(), ids); err != nil {
		t.Fatal(err)
	}

	stores, batches := 0, 0
	for _, r := range s.Requests() {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v2/store"):
			stores++
		case strings.HasSuffix(r.URL.Path, "/products"):
			batches++
			if inc := r.URL.Query().Get("include"); inc != "variants,images" {
				t.Fatalf("products request %s include=%q", r.URL, inc)
			}
		}
	}

	if stores != 1 || batches != 3 {
		t.Fatalf("stores=%d batches=%d", stores, batches)
	}
}

func TestAvailabilityRules(t *testing.T) {
	tests := []struct {
		name, availability, tracking string
		productInv, variantInv       int
		disabled, want               bool
	}{
		{"untracked", "available", "none", 0, 0, false, true},
		{"preorder", "preorder", "none", 0, 0, false, true},
		{"disabled product", "disabled", "none", 0, 0, false, false},
		{"purchasing disabled", "available", "none", 0, 0, true, false},
		{"product stock", "available", "product", 3, 0, false, true},
		{"product no stock", "available", "product", 0, 9, false, false},
		{"variant stock", "available", "variant", 0, 2, false, true},
		{"variant no stock", "available", "variant", 9, 0, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := bcProduct{Availability: tc.availability, Tracking: tc.tracking, Inventory: tc.productInv}
			v := bcVariant{Inventory: tc.variantInv, PurchasingDisabled: tc.disabled}

			if got := available(p, v); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestFetchRejectsMissingPrice(t *testing.T) {
	c, s := newClient(t)
	s.Update(func(sn *bigcommercetest.Snapshot) {
		v := sn.Products[0]["variants"].([]any)[0].(map[string]any)
		delete(v, "calculated_price")
	})

	products, invalid, err := c.Fetch(context.Background(), []int{101, 102})
	if err != nil {
		t.Fatal(err)
	}

	if len(products) != 1 || len(invalid) != 1 || invalid[0].ProductID != ProductID(101) || !strings.Contains(invalid[0].Reason, "price") {
		t.Fatalf("products=%d invalid=%+v", len(products), invalid)
	}
}

func TestFetchStoreErrorAborts(t *testing.T) {
	c, s := newClient(t)
	s.Update(func(sn *bigcommercetest.Snapshot) { sn.Store["currency"] = "usd" })

	if _, _, err := c.Fetch(context.Background(), []int{101}); err == nil {
		t.Fatal("bad currency accepted")
	}

	c.Token = "wrong"
	if _, _, err := c.Fetch(context.Background(), []int{101}); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("err %v", err)
	}
}

func TestFetchDropsUnresolvedCategories(t *testing.T) {
	c, s := newClient(t)
	s.Update(func(sn *bigcommercetest.Snapshot) {
		sn.Categories = sn.Categories[:2] // category 3 (Gifts) no longer resolves; 103 only had Gifts
	})

	products, invalid, err := c.Fetch(context.Background(), []int{102, 103})
	if err != nil {
		t.Fatal(err)
	}

	if len(products) != 1 || len(products[0].Categories) != 1 || products[0].Categories[0] != "Apparel" {
		t.Fatalf("products %+v", products)
	}

	if len(invalid) != 1 || invalid[0].ProductID != ProductID(103) || !strings.Contains(invalid[0].Reason, "categories") {
		t.Fatalf("invalid %+v", invalid)
	}
}
