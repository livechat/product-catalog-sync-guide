// Package state persists uploaded product IDs and the last-sync watermark.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

type State struct {
	ProductIDs []string  `json:"product_ids"`
	Watermark  time.Time `json:"watermark"`
	// Inventory is the last listed product-level inventory_level per Text product ID; a control-panel stock edit leaves date_modified unchanged.
	Inventory map[string]int `json:"inventory,omitempty"`
	// CatalogID is the Text catalog the product IDs were uploaded to; empty in state written before it was recorded.
	CatalogID string `json:"catalog_id,omitempty"`
}

var ErrLocked = errors.New("another catalog-sync process is using the state file; stop it first")

// Load returns a zero State if the file is missing; a corrupt file is an error.
func Load(path string) (State, error) {
	var s State
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("read state %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("parse state %s: %w", path, err)
	}
	return s, nil
}

// Save atomically writes s (sorted, deduped IDs) via temp file + rename.
func Save(path string, s State) error {
	s.ProductIDs = slices.Compact(slices.Sorted(slices.Values(s.ProductIDs)))
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".state-*") // created 0600
	if err != nil {
		return fmt.Errorf("save state %s: %w", path, err)
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(b)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("save state %s: %w", path, err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("save state %s: %w", path, err)
	}
	return nil
}

// Lock takes an exclusive non-blocking flock on path+".lock" until unlock is called.
func Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock %s: %w", path+".lock", err)
	}
	return func() { f.Close() }, nil
}
