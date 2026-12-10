package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce"
	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce/bigcommercetest"
	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
	"github.com/livechat/product-catalog-sync-guide/internal/catalogsync"
	"github.com/livechat/product-catalog-sync-guide/internal/config"
	"github.com/livechat/product-catalog-sync-guide/internal/state"
	"github.com/livechat/product-catalog-sync-guide/internal/textapi/texttest"
)

const snapshot = "../../testdata/bigcommerce-snapshot.json"

// setEnv points the config at the fakes and returns the state file path.
func setEnv(t *testing.T, bc *bigcommercetest.Server, tx *texttest.Server) string {
	t.Helper()

	stateFile := filepath.Join(t.TempDir(), "state", "state.json")
	for k, v := range map[string]string{
		"BIGCOMMERCE_API_URL":        bc.URL(),
		"BIGCOMMERCE_STORE_HASH":     bigcommercetest.StoreHash,
		"BIGCOMMERCE_ACCESS_TOKEN":   bigcommercetest.Token,
		"TEXT_PRODUCT_DIRECTORY_URL": tx.URL(),
		"TEXT_BASIC_AUTH":            texttest.Auth,
		"STATE_FILE":                 stateFile,
		"POLL_INTERVAL":              "1ms",
		"WEBHOOK_SECRET":             "",
		"WEBHOOK_PUBLIC_URL":         "",
	} {
		t.Setenv(k, v)
	}

	return stateFile
}

func TestHelp(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"--help"}, &out); err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{"serve", "once", "register-webhooks"} {
		if !strings.Contains(out.String(), cmd) {
			t.Fatalf("usage lacks %s:\n%s", cmd, out.String())
		}
	}

	if err := Run(context.Background(), []string{"bogus"}, &out); err == nil {
		t.Fatal("unknown command accepted")
	}
}

func TestOnceFullThroughHTTP(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	setEnv(t, bc, tx)

	var logs bytes.Buffer
	if err := Run(context.Background(), []string{"once", "full"}, &logs); err != nil {
		t.Fatal(err, logs.String())
	}

	if n := len(tx.Uploads()); n != 1 {
		t.Fatalf("%d uploads", n)
	}

	if !strings.Contains(logs.String(), `"failed_count"`) {
		t.Fatalf("logs lack failed_count:\n%s", logs.String())
	}
}

func TestOnceReturnsSyncError(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	setEnv(t, bc, tx)
	tx.Status = "failed"

	if err := Run(context.Background(), []string{"once", "full"}, &bytes.Buffer{}); err == nil {
		t.Fatal("failed import returned nil")
	}
}

func TestOnceDryRun(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	stateFile := setEnv(t, bc, tx)
	t.Setenv("TEXT_BASIC_AUTH", "")

	// A dry run neither needs Text credentials nor the state lock.
	unlock, err := state.Lock(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	out := filepath.Join(t.TempDir(), "out", "products.json")
	if err := Run(context.Background(), []string{"once", "full", "--dry-run", "--output", out}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if n := tx.RequestCount(); n != 0 {
		t.Fatalf("%d Text requests", n)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile("../../testdata/bigcommerce-products.json")
	if err != nil {
		t.Fatal(err)
	}

	var golden []catalog.Product
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}

	// The golden also maps disabled product 106, which a sync never uploads.
	want, err := catalog.Encode(slices.DeleteFunc(golden, func(p catalog.Product) bool { return p.ID == bigcommerce.ProductID(106) }))
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("preview differs from golden:\n%s", got)
	}
}

func TestOnceRefusesWhileLocked(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	stateFile := setEnv(t, bc, tx)

	unlock, err := state.Lock(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	err = Run(context.Background(), []string{"once", "incremental"}, &bytes.Buffer{})
	if !errors.Is(err, state.ErrLocked) || !strings.Contains(err.Error(), "serve is running; stop it first") {
		t.Fatalf("got %v", err)
	}

	if tx.RequestCount() != 0 || len(bc.Requests()) != 0 {
		t.Fatal("locked run contacted an API")
	}
}

func TestRegisterWebhooksRequiresPublicURL(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	setEnv(t, bc, tx)
	t.Setenv("WEBHOOK_SECRET", "s3cret")

	if err := Run(context.Background(), []string{"register-webhooks"}, &bytes.Buffer{}); err == nil {
		t.Fatal("missing WEBHOOK_PUBLIC_URL accepted")
	}

	if len(bc.Requests()) != 0 {
		t.Fatal("contacted BigCommerce")
	}
}

func TestQueueMerge(t *testing.T) {
	q := newQueue()
	q.push(catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: []int{2}})
	q.push(catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: []int{1, 2}})

	got, ok := q.pop()
	want := catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: []int{1, 2}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}

	if _, ok := q.pop(); ok {
		t.Fatal("queue not drained")
	}

	q.push(catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: []int{1}})
	q.push(catalogsync.Request{Mode: catalogsync.Full})
	q.push(catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: []int{2}})

	if got, _ := q.pop(); !reflect.DeepEqual(got, catalogsync.Request{Mode: catalogsync.Full}) {
		t.Fatalf("got %+v", got)
	}

	if len(q.signal) != 1 {
		t.Fatalf("signal buffered %d", len(q.signal))
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

func TestServeWebhookTriggersUpload(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	setEnv(t, bc, tx)
	t.Setenv("WEBHOOK_SECRET", "s3cret")
	t.Setenv("WEBHOOK_DEBOUNCE", "10ms")
	t.Setenv("WEBHOOK_MAX_DELAY", "50ms")
	t.Setenv("FULL_SYNC_INTERVAL", "1h")
	t.Setenv("INCREMENTAL_SYNC_INTERVAL", "1h")

	cfg, err := config.Load(true)
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, ln, slog.New(slog.NewJSONHandler(&logs, nil))) }()

	waitFor(t, "startup full sync", func() bool { return len(tx.Uploads()) == 1 })

	base := "http://" + ln.Addr().String()
	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz %d", resp.StatusCode)
	}

	bc.Update(func(s *bigcommercetest.Snapshot) {
		for _, p := range s.Products {
			if p["id"].(float64) == 101 {
				p["variants"].([]any)[0].(map[string]any)["calculated_price"] = 15.0
			}
		}
	})

	req, _ := http.NewRequest(http.MethodPost, base+"/webhooks/bigcommerce",
		strings.NewReader(`{"scope":"store/product/updated","data":{"type":"product","id":101}}`))
	req.Header.Set("X-Webhook-Secret", "s3cret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("webhook %d", resp.StatusCode)
	}

	waitFor(t, "webhook upload", func() bool { return len(tx.Uploads()) == 2 })

	up := tx.Uploads()[1]
	if len(up) != 1 || up[0].ID != bigcommerce.ProductID(101) || *up[0].Variants[0].Price != 15 {
		t.Fatalf("upload %+v", up)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}

	if !strings.Contains(logs.String(), `"sync complete"`) {
		t.Fatalf("logs:\n%s", logs.String())
	}
}

func TestServeWithoutSecretDisablesWebhooks(t *testing.T) {
	bc := bigcommercetest.NewServer(t, snapshot)
	tx := texttest.NewServer(t)
	setEnv(t, bc, tx)
	tx.Status = "failed" // a failing startup sync is logged, not fatal

	cfg, err := config.Load(true)
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, ln, slog.New(slog.NewJSONHandler(&logs, nil))) }()

	waitFor(t, "startup full sync", func() bool { return len(tx.Uploads()) == 1 })

	resp, err := http.Post("http://"+ln.Addr().String()+"/webhooks/bigcommerce", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("webhook %d", resp.StatusCode)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"webhook mode is disabled", `"sync failed"`, `"mode":"full"`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs lack %s:\n%s", want, logs.String())
		}
	}
}
