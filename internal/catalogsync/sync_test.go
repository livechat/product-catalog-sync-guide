package catalogsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce"
	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce/bigcommercetest"
	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
	"github.com/livechat/product-catalog-sync-guide/internal/state"
	"github.com/livechat/product-catalog-sync-guide/internal/textapi"
	"github.com/livechat/product-catalog-sync-guide/internal/textapi/texttest"
)

var now = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

type fixture struct {
	r   *Runner
	bc  *bigcommercetest.Server
	tx  *texttest.Server
	log *bytes.Buffer
}

func newFixture(t *testing.T) fixture {
	bc := bigcommercetest.NewServer(t, "../../testdata/bigcommerce-snapshot.json")
	tx := texttest.NewServer(t)
	log := &bytes.Buffer{}

	return fixture{
		r: &Runner{
			Store:             &bigcommerce.Client{BaseURL: bc.URL(), StoreHash: bigcommercetest.StoreHash, Token: bigcommercetest.Token, HTTP: http.DefaultClient},
			Text:              &textapi.Client{BaseURL: tx.URL(), Auth: texttest.Auth, HTTP: http.DefaultClient},
			StateFile:         filepath.Join(t.TempDir(), "state", "state.json"),
			PollInterval:      time.Millisecond,
			ImportTimeout:     5 * time.Second,
			MaxDeleteFraction: 0.5,
			Log:               slog.New(slog.NewJSONHandler(log, nil)),
			Now:               func() time.Time { return now },
		},
		bc: bc, tx: tx, log: log,
	}
}

func ids(n ...int) []string {
	out := make([]string, len(n))
	for i, id := range n {
		out[i] = bigcommerce.ProductID(id)
	}

	return out
}

func productIDs(products []catalog.Product) []string {
	var out []string
	for _, p := range products {
		out = append(out, p.ID)
	}

	return out
}

// listed is the fixture's product-level inventory_level for every listed product.
func listed() map[string]int {
	return map[string]int{
		bigcommerce.ProductID(101): 0, bigcommerce.ProductID(102): 0, bigcommerce.ProductID(103): 10, bigcommerce.ProductID(104): 0,
		bigcommerce.ProductID(105): 0, bigcommerce.ProductID(106): 0, bigcommerce.ProductID(107): 0,
	}
}

func (f fixture) save(t *testing.T, s state.State) {
	t.Helper()
	if err := state.Save(f.r.StateFile, s); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) load(t *testing.T) state.State {
	t.Helper()
	s, err := state.Load(f.r.StateFile)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func (f fixture) setProduct(id int, fn func(map[string]any)) {
	f.bc.Update(func(s *bigcommercetest.Snapshot) {
		for _, p := range s.Products {
			if int(p["id"].(float64)) == id {
				fn(p)
			}
		}
	})
}

func TestFullSyncUploadsAndRecordsState(t *testing.T) {
	f := newFixture(t)

	res, err := f.r.Run(context.Background(), Request{Mode: Full})
	if err != nil {
		t.Fatal(err)
	}

	up := f.tx.Uploads()
	if len(up) != 1 || !slices.Equal(productIDs(up[0]), ids(101, 102, 103, 104)) {
		t.Fatalf("uploads %v", up)
	}

	if res.Uploaded != 4 || res.Invalid != 1 || res.JobID == "" {
		t.Fatalf("result %+v", res)
	}

	s := f.load(t)
	if !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104)) || !s.Watermark.Equal(now) {
		t.Fatalf("state %+v", s)
	}
}

func TestFirstSyncCreatesCatalogOnce(t *testing.T) {
	f := newFixture(t)
	f.tx.CatalogID = ""

	for range 2 {
		if _, err := f.r.Run(context.Background(), Request{Mode: Full}); err != nil {
			t.Fatal(err)
		}
	}

	if n, up := f.tx.Created(), f.tx.Uploads(); n != 1 || len(up) != 2 {
		t.Fatalf("created %d catalogs, %d uploads", n, len(up))
	}

	if s := f.load(t); s.CatalogID != texttest.DefaultCatalogID {
		t.Fatalf("state catalog %q", s.CatalogID)
	}
}

func TestCatalogChangeRefused(t *testing.T) {
	f := newFixture(t)
	old := state.State{ProductIDs: ids(101, 102, 103, 104, 105), Watermark: now.Add(-time.Hour), Inventory: listed(), CatalogID: "22222222-2222-4222-8222-222222222222"}
	f.save(t, old)

	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); !errors.Is(err, ErrCatalogChanged) {
		t.Fatalf("err = %v", err)
	}

	if len(f.tx.Uploads()) != 0 || len(f.tx.Deleted()) != 0 {
		t.Fatalf("uploads %v deleted %v", f.tx.Uploads(), f.tx.Deleted())
	}

	if s := f.load(t); s.CatalogID != old.CatalogID || !s.Watermark.Equal(old.Watermark) {
		t.Fatalf("state changed: %+v", s)
	}
}

func TestIncrementalUploadsOnlyChanged(t *testing.T) {
	f := newFixture(t)
	watermark := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104), Watermark: watermark, Inventory: listed()})
	f.setProduct(101, func(p map[string]any) { p["date_modified"] = watermark.Add(-time.Minute).Format(time.RFC3339) }) // inside skew margin
	f.setProduct(102, func(p map[string]any) { p["date_modified"] = "2025-03-01T00:00:00+00:00" })

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental, ProductIDs: []int{103, 105}}); err != nil {
		t.Fatal(err)
	}

	up := f.tx.Uploads()
	if len(up) != 1 || !slices.Equal(productIDs(up[0]), ids(101, 102, 103)) {
		t.Fatalf("uploads %v", up)
	}

	if len(f.tx.Deleted()) != 0 {
		t.Fatalf("deleted %v", f.tx.Deleted())
	}

	if s := f.load(t); !s.Watermark.Equal(now) {
		t.Fatalf("watermark %v", s.Watermark)
	}
}

func TestPriceChangeAppearsNextRun(t *testing.T) {
	f := newFixture(t)
	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); err != nil {
		t.Fatal(err)
	}

	f.setProduct(101, func(p map[string]any) {
		p["variants"].([]any)[0].(map[string]any)["calculated_price"] = 15.0
		p["date_modified"] = now.Add(time.Hour).Format(time.RFC3339)
	})
	f.r.Now = func() time.Time { return now.Add(2 * time.Hour) }

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	up := f.tx.Uploads()
	if len(up) != 2 || len(up[1]) != 1 || up[1][0].ID != bigcommerce.ProductID(101) || *up[1][0].Variants[0].Price != 15 {
		t.Fatalf("uploads %+v", up)
	}
}

func TestRemovedProductsDeleted(t *testing.T) {
	f := newFixture(t)
	// 105 hidden, 106 disabled, 999 deleted from the store; nothing changed since the watermark.
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 105, 106, 999), Watermark: now.Add(-time.Hour), Inventory: listed()})

	res, err := f.r.Run(context.Background(), Request{Mode: Incremental})
	if err != nil {
		t.Fatal(err)
	}

	if len(f.tx.Uploads()) != 0 {
		t.Fatalf("uploads %v", f.tx.Uploads())
	}

	if got := f.tx.Deleted(); !slices.Equal(slices.Sorted(slices.Values(got)), ids(105, 106, 999)) || res.Deleted != 3 {
		t.Fatalf("deleted %v result %+v", got, res)
	}

	if s := f.load(t); !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104)) || !s.Watermark.Equal(now) {
		t.Fatalf("state %+v", s)
	}
}

func TestInvalidProductSkippedAndDeleted(t *testing.T) {
	f := newFixture(t)
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 107)})

	res, err := f.r.Run(context.Background(), Request{Mode: Full})
	if err != nil {
		t.Fatal(err)
	}

	if up := f.tx.Uploads(); len(up) != 1 || slices.Contains(productIDs(up[0]), bigcommerce.ProductID(107)) {
		t.Fatalf("uploads %v", up)
	}

	if got := f.tx.Deleted(); !slices.Equal(got, ids(107)) || res.Invalid != 1 {
		t.Fatalf("deleted %v result %+v", got, res)
	}

	if s := f.load(t); slices.Contains(s.ProductIDs, bigcommerce.ProductID(107)) || !s.Watermark.Equal(now) {
		t.Fatalf("state %+v", s)
	}

	if !strings.Contains(f.log.String(), `"product_id":"bigcommerce-product-107"`) {
		t.Fatalf("no invalid-product warning in log:\n%s", f.log)
	}
}

func TestMassDeleteGuard(t *testing.T) {
	f := newFixture(t)
	f.save(t, state.State{ProductIDs: ids(101, 102)})
	f.bc.Update(func(s *bigcommercetest.Snapshot) { s.Products = nil })

	before, err := os.ReadFile(f.r.StateFile)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.r.Run(context.Background(), Request{Mode: Full})
	if !errors.Is(err, ErrMassDelete) || !strings.Contains(err.Error(), "--allow-mass-delete") {
		t.Fatalf("err = %v", err)
	}

	if len(f.tx.Deleted()) != 0 {
		t.Fatalf("deleted %v", f.tx.Deleted())
	}

	if after, _ := os.ReadFile(f.r.StateFile); !bytes.Equal(before, after) {
		t.Fatalf("state changed: %s", after)
	}

	if _, err = f.r.Run(context.Background(), Request{Mode: Full, AllowMassDelete: true}); err != nil {
		t.Fatal(err)
	}

	if got := f.tx.Deleted(); len(got) != 2 {
		t.Fatalf("deleted %v", got)
	}

	if s := f.load(t); len(s.ProductIDs) != 0 {
		t.Fatalf("state %+v", s)
	}
}

func TestFailedCountKeepsWatermark(t *testing.T) {
	f := newFixture(t)
	f.tx.FailedCount = 1
	watermark := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 105), Watermark: watermark})

	// A failed import must not block removals: 105 (hidden) is still deleted.
	res, err := f.r.Run(context.Background(), Request{Mode: Full})
	if err == nil || !strings.Contains(err.Error(), "1 failed products") || res.FailedCount != 1 {
		t.Fatalf("err = %v result %+v", err, res)
	}

	if got := f.tx.Deleted(); !slices.Equal(got, ids(105)) || res.Deleted != 1 {
		t.Fatalf("deleted %v result %+v", got, res)
	}

	s := f.load(t)
	if !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104)) || !s.Watermark.Equal(watermark) {
		t.Fatalf("state %+v", s)
	}

	if !strings.Contains(f.log.String(), `"failed_count":1`) || !strings.Contains(f.log.String(), "/v1/catalogs/imports/"+res.JobID) {
		t.Fatalf("log lacks failed_count or status URL:\n%s", f.log)
	}
}

func TestWaitTimeoutStillDeletes(t *testing.T) {
	f := newFixture(t)
	f.tx.Status = "pending"
	f.r.ImportTimeout = 20 * time.Millisecond
	watermark := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 105), Watermark: watermark})

	_, err := f.r.Run(context.Background(), Request{Mode: Full})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}

	if got := f.tx.Deleted(); !slices.Equal(got, ids(105)) {
		t.Fatalf("deleted %v", got)
	}

	if s := f.load(t); !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104)) || !s.Watermark.Equal(watermark) {
		t.Fatalf("state %+v", s)
	}
}

func TestFailedImportAndMassDeleteGuardBothReported(t *testing.T) {
	f := newFixture(t)
	f.tx.Status = "failed"
	f.save(t, state.State{ProductIDs: ids(901, 902, 903)})

	_, err := f.r.Run(context.Background(), Request{Mode: Full})
	if !errors.Is(err, ErrMassDelete) || !strings.Contains(err.Error(), "import job failed") {
		t.Fatalf("err = %v", err)
	}

	if len(f.tx.Deleted()) != 0 {
		t.Fatalf("deleted %v", f.tx.Deleted())
	}
}

func TestDeleteFailureKeepsIDAndWatermark(t *testing.T) {
	f := newFixture(t)
	f.tx.FailDelete = map[string]bool{bigcommerce.ProductID(106): true}
	watermark := now.Add(-time.Hour)
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 105, 106, 999), Watermark: watermark, Inventory: listed()})

	res, err := f.r.Run(context.Background(), Request{Mode: Incremental})
	if err == nil || !strings.Contains(err.Error(), bigcommerce.ProductID(106)) {
		t.Fatalf("err = %v", err)
	}

	if got := f.tx.Deleted(); !slices.Equal(slices.Sorted(slices.Values(got)), ids(105, 999)) || res.Deleted != 2 {
		t.Fatalf("deleted %v result %+v", got, res)
	}

	if s := f.load(t); !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104, 106)) || !s.Watermark.Equal(watermark) {
		t.Fatalf("state %+v", s)
	}
}

func TestNoCatalogDropsStaleWithWarning(t *testing.T) {
	f := newFixture(t)
	f.tx.CatalogID = ""
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 105), Watermark: now.Add(-time.Hour), Inventory: listed()})

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	if s := f.load(t); slices.Contains(s.ProductIDs, bigcommerce.ProductID(105)) {
		t.Fatalf("state %+v", s)
	}

	if !strings.Contains(f.log.String(), `"level":"WARN","msg":"no Text catalog`) || !strings.Contains(f.log.String(), `"stale_count":1`) {
		t.Fatalf("no warning in log:\n%s", f.log)
	}
}

func TestDryRunNoTextCalls(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out", "products.json")

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental, DryRun: true, Output: out}); err != nil {
		t.Fatal(err)
	}

	if n := f.tx.RequestCount(); n != 0 {
		t.Fatalf("%d Text requests", n)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	// The golden also maps disabled product 106, which a sync never uploads.
	b, err := os.ReadFile("../../testdata/bigcommerce-products.json")
	if err != nil {
		t.Fatal(err)
	}

	var golden []catalog.Product
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}

	want, err := catalog.Encode(slices.DeleteFunc(golden, func(p catalog.Product) bool { return p.ID == bigcommerce.ProductID(106) }))
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("dry-run output differs from golden:\n%s", got)
	}

	if _, err := os.Stat(f.r.StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file written: %v", err)
	}
}

func TestMassDeleteGuardFraction(t *testing.T) {
	f := newFixture(t)
	watermark := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	// 5 of 9 state IDs are gone from the store; re-uploading 101-104 must not dilute the fraction.
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104, 995, 996, 997, 998, 999), Watermark: watermark})

	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); !errors.Is(err, ErrMassDelete) {
		t.Fatalf("err = %v", err)
	}

	if len(f.tx.Uploads()) != 1 || len(f.tx.Deleted()) != 0 {
		t.Fatalf("uploads %d deleted %v", len(f.tx.Uploads()), f.tx.Deleted())
	}

	if s := f.load(t); !s.Watermark.Equal(watermark) || !slices.Equal(s.ProductIDs, ids(101, 102, 103, 104, 995, 996, 997, 998, 999)) {
		t.Fatalf("state %+v", s)
	}
}

// The guard's denominator is the state as loaded, before this run's upload adds new IDs.
func TestMassDeleteGuardCountsStateBeforeUpload(t *testing.T) {
	for _, gone := range [][]int{
		{901, 902, 903, 904, 905, 906, 907, 908, 909, 910},
		{901, 902, 903}, // 3 > 0.5*3 refuses; counting the 4 new uploads (3 > 0.5*7) would not
	} {
		f := newFixture(t)
		f.save(t, state.State{ProductIDs: ids(gone...)})

		if _, err := f.r.Run(context.Background(), Request{Mode: Full}); !errors.Is(err, ErrMassDelete) {
			t.Fatalf("%d stale: err = %v", len(gone), err)
		}

		if len(f.tx.Uploads()) != 1 || len(f.tx.Deleted()) != 0 {
			t.Fatalf("%d stale: uploads %d deleted %v", len(gone), len(f.tx.Uploads()), f.tx.Deleted())
		}
	}
}

// A full run where every eligible product is invalid counts as "no eligible products".
func TestMassDeleteGuardAllInvalid(t *testing.T) {
	f := newFixture(t)
	f.r.MaxDeleteFraction = 1.0
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104)})
	f.bc.Update(func(s *bigcommercetest.Snapshot) {
		for _, p := range s.Products {
			p["images"] = []any{}
		}
	})

	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); !errors.Is(err, ErrMassDelete) {
		t.Fatalf("err = %v", err)
	}

	if len(f.tx.Uploads()) != 0 || len(f.tx.Deleted()) != 0 {
		t.Fatalf("uploads %d deleted %v", len(f.tx.Uploads()), f.tx.Deleted())
	}
}

func TestIncrementalDetectsStockChangeWithoutDateModified(t *testing.T) {
	f := newFixture(t)
	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); err != nil {
		t.Fatal(err)
	}

	// A control-panel stock edit leaves date_modified unchanged.
	f.setProduct(103, func(p map[string]any) { p["inventory_level"] = 0.0 })
	f.r.Now = func() time.Time { return now.Add(2 * time.Hour) }

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	up := f.tx.Uploads()
	if len(up) != 2 || !slices.Equal(productIDs(up[1]), ids(103)) || *up[1][0].Variants[0].Available {
		t.Fatalf("uploads %+v", up)
	}

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	if up := f.tx.Uploads(); len(up) != 2 {
		t.Fatalf("unchanged run uploaded %+v", up[2:])
	}
}

func TestIncrementalMissingInventoryEntryCountsAsChanged(t *testing.T) {
	f := newFixture(t)
	// A state file from before inventory tracking: no Inventory field.
	f.save(t, state.State{ProductIDs: ids(101, 102, 103, 104), Watermark: now.Add(-time.Hour)})

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	if up := f.tx.Uploads(); len(up) != 1 || !slices.Equal(productIDs(up[0]), ids(101, 102, 103, 104)) {
		t.Fatalf("uploads %v", up)
	}

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	if up := f.tx.Uploads(); len(up) != 1 {
		t.Fatalf("second run uploaded %v", up[1:])
	}
}

func TestInventoryNotUpdatedOnFailedRun(t *testing.T) {
	f := newFixture(t)
	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); err != nil {
		t.Fatal(err)
	}

	f.setProduct(103, func(p map[string]any) { p["inventory_level"] = 0.0 })
	f.tx.FailedCount = 1

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err == nil {
		t.Fatal("failed import accepted")
	}

	if s := f.load(t); s.Inventory[bigcommerce.ProductID(103)] != 10 {
		t.Fatalf("inventory %v", s.Inventory)
	}

	f.tx.FailedCount = 0
	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	if up := f.tx.Uploads(); len(up) != 3 || !slices.Equal(productIDs(up[2]), ids(103)) {
		t.Fatalf("retry uploads %v", up)
	}
}

func TestInventoryPrunedForRemovedProducts(t *testing.T) {
	f := newFixture(t)
	if _, err := f.r.Run(context.Background(), Request{Mode: Full}); err != nil {
		t.Fatal(err)
	}

	f.bc.Update(func(s *bigcommercetest.Snapshot) {
		s.Products = slices.DeleteFunc(s.Products, func(p map[string]any) bool { return p["id"].(float64) == 104 })
	})

	if _, err := f.r.Run(context.Background(), Request{Mode: Incremental}); err != nil {
		t.Fatal(err)
	}

	want := listed()
	for _, id := range ids(104, 105, 106) { // 104 removed; 105 and 106 were never eligible
		delete(want, id)
	}

	if s := f.load(t); !maps.Equal(s.Inventory, want) {
		t.Fatalf("inventory %v, want %v", s.Inventory, want)
	}
}
