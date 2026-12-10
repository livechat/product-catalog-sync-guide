package state

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLoadMissing(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || len(s.ProductIDs) != 0 || !s.Watermark.IsZero() {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "state.json")
	wm := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := Save(p, State{ProductIDs: []string{"b", "a", "a"}, Watermark: wm}); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.ProductIDs, []string{"a", "b"}) || !s.Watermark.Equal(wm) {
		t.Fatalf("got %+v", s)
	}
}

func TestLoadCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte("{"), 0o600)
	if _, err := Load(p); err == nil {
		t.Fatal("expected error")
	}
	if b, _ := os.ReadFile(p); string(b) != "{" {
		t.Fatalf("file changed: %q", b)
	}
}

func TestLockExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	unlock, err := Lock(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(p); !errors.Is(err, ErrLocked) {
		t.Fatalf("got %v", err)
	}
	unlock()
	unlock, err = Lock(p)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestInventoryRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	inv := map[string]int{"bigcommerce-product-101": 5, "bigcommerce-product-102": 0}
	if err := Save(p, State{ProductIDs: []string{"x"}, Inventory: inv}); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Inventory, inv) {
		t.Fatalf("got %+v", s)
	}
}

func TestLoadWithoutInventory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"product_ids":["a"],"watermark":"2026-01-02T03:04:05Z"}`), 0o600)
	s, err := Load(p)
	if err != nil || s.Inventory != nil || !reflect.DeepEqual(s.ProductIDs, []string{"a"}) {
		t.Fatalf("got %+v, %v", s, err)
	}
}
