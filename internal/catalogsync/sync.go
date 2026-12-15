// Package catalogsync is the one sync algorithm behind full, incremental and webhook-triggered runs.
package catalogsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce"
	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
	"github.com/livechat/product-catalog-sync-guide/internal/state"
	"github.com/livechat/product-catalog-sync-guide/internal/textapi"
)

// skewMargin re-sends products modified shortly before the watermark, covering clock skew.
const skewMargin = 2 * time.Minute

type Mode string

const (
	Full        Mode = "full"
	Incremental Mode = "incremental"
)

// Request is one run; a webhook run is Incremental with the event ProductIDs.
type Request struct {
	Mode            Mode
	ProductIDs      []int
	DryRun          bool
	Output          string
	AllowMassDelete bool
}

type Runner struct {
	Store                       *bigcommerce.Client
	Text                        *textapi.Client
	StateFile                   string
	PollInterval, ImportTimeout time.Duration
	MaxDeleteFraction           float64
	Log                         *slog.Logger
	Now                         func() time.Time
}

type Result struct {
	JobID                                   string
	Uploaded, Invalid, Deleted, FailedCount int
}

var ErrCatalogChanged = errors.New("the state file belongs to another Text catalog; set TEXT_CATALOG_ID back to it, or delete the state file to fill the new catalog with a full upload (products in the old catalog stay there)")

var ErrMassDelete = errors.New("refusing to delete this many products from Text; if the removals are genuine, run once with --allow-mass-delete")

// Run syncs the store to Text. Deletions run even when the upload failed; the watermark advances only when the upload (if any) and all deletions succeeded.
func (r *Runner) Run(ctx context.Context, req Request) (Result, error) {
	var res Result

	start := r.Now()
	st, err := state.Load(r.StateFile)
	if err != nil {
		return res, err
	}

	listing, err := r.Store.List(ctx)
	if err != nil {
		return res, err
	}

	all := req.Mode == Full || req.DryRun || st.Watermark.IsZero()
	since := st.Watermark.Add(-skewMargin)
	eligible := map[string]bool{}
	levels := map[string]int{}

	var changed []int

	for _, s := range listing {
		id := bigcommerce.ProductID(s.ID)
		levels[id] = s.InventoryLevel

		if !s.Visible || s.Availability == "disabled" {
			continue
		}

		eligible[id] = true
		// A control-panel stock edit does not change date_modified, so a missing or different level also counts as changed.
		level, known := st.Inventory[id]
		if all || !s.Modified.Before(since) || slices.Contains(req.ProductIDs, s.ID) || !known || level != s.InventoryLevel {
			changed = append(changed, s.ID)
		}
	}

	products, invalid, err := r.Store.Fetch(ctx, changed)
	if err != nil {
		return res, err
	}

	res.Invalid = len(invalid)
	bad := map[string]bool{}

	for _, inv := range invalid {
		r.Log.Warn("product skipped", "product_id", inv.ProductID, "reason", inv.Reason)
		bad[inv.ProductID] = true
	}

	if req.DryRun {
		data, err := catalog.Encode(products)
		if err != nil {
			return res, err
		}

		if err := writeFile(req.Output, data); err != nil {
			return res, fmt.Errorf("write catalog preview: %w", err)
		}

		r.Log.Info("dry run complete; no Text writes", "product_count", len(products), "invalid_count", res.Invalid, "file", req.Output)

		return res, nil
	}

	catalogID, _, err := r.Text.Catalog(ctx, false)
	if err != nil {
		return res, err
	}

	// State lists what was uploaded to one catalog; used against another it would delete there and upload only changes.
	if st.CatalogID != "" && st.CatalogID != catalogID {
		r.Log.Error("text catalog changed", "state_catalog_id", st.CatalogID, "catalog_id", catalogID)

		return res, ErrCatalogChanged
	}

	if catalogID == "" && len(products) > 0 {
		if catalogID, _, err = r.Text.Catalog(ctx, true); err != nil {
			return res, err
		}
	}

	st.CatalogID = catalogID

	// The guard compares against state as loaded, before this run's upload adds IDs.
	stateCount := len(st.ProductIDs)
	// A run that fetched every eligible product knows how many are valid; all invalid counts as none eligible.
	validEligible := len(eligible)
	if all {
		validEligible = len(products)
	}

	// A failed or unknown upload must not block removals; it only holds the watermark.
	var uploadErr error
	if len(products) > 0 {
		uploadErr = r.upload(ctx, &st, catalogID, products, &res)
		if uploadErr != nil && ctx.Err() != nil {
			return res, uploadErr
		}
	}

	var stale []string

	for _, id := range st.ProductIDs {
		if !eligible[id] || bad[id] {
			stale = append(stale, id)
		}
	}

	if len(stale) > 0 && !req.AllowMassDelete &&
		(validEligible == 0 || float64(len(stale)) > r.MaxDeleteFraction*float64(stateCount)) {
		r.Log.Error(
			"refusing mass deletion",
			"stale_count", len(stale),
			"state_count", stateCount,
			"eligible_count", validEligible,
			"max_delete_fraction", r.MaxDeleteFraction,
		)

		return res, errors.Join(uploadErr, ErrMassDelete)
	}

	if len(stale) > 0 {
		if err := r.deleteStale(ctx, &st, catalogID, stale, &res); err != nil {
			return res, errors.Join(uploadErr, err)
		}
	}

	if uploadErr != nil {
		return res, uploadErr
	}

	st.Watermark = start
	// Recorded only on full success, so a failed run re-fetches the same products next time.
	maps.DeleteFunc(st.Inventory, func(id string, _ int) bool { _, ok := levels[id]; return !ok })
	if st.Inventory == nil {
		st.Inventory = map[string]int{}
	}

	for _, id := range changed {
		pid := bigcommerce.ProductID(id)
		st.Inventory[pid] = levels[pid]
	}

	if err := state.Save(r.StateFile, st); err != nil {
		return res, err
	}

	r.Log.Info(
		"sync complete",
		"mode", string(req.Mode),
		"uploaded_count", res.Uploaded,
		"invalid_count", res.Invalid,
		"deleted_count", res.Deleted,
	)

	return res, nil
}

// upload records the IDs in state before sending, so a product that lands in Text after a lost response can still be deleted.
func (r *Runner) upload(ctx context.Context, st *state.State, catalogID string, products []catalog.Product, res *Result) error {
	data, err := catalog.Encode(products)
	if err != nil {
		return err
	}

	for _, p := range products {
		st.ProductIDs = append(st.ProductIDs, p.ID)
	}

	if err := state.Save(r.StateFile, *st); err != nil {
		return err
	}

	id, err := r.Text.Upload(ctx, catalogID, data)
	if err != nil {
		return err
	}

	res.JobID = id
	r.Log.Info("import queued", "job_id", id, "product_count", len(products))

	waitCtx, cancel := context.WithTimeout(ctx, r.ImportTimeout)
	defer cancel()

	job, err := r.Text.Wait(waitCtx, id, r.PollInterval, func(j textapi.Job) {
		r.Log.Info(
			"import status",
			"job_id", j.ID,
			"status", j.Status,
			"total", *j.Total,
			"indexed_count", *j.Indexed,
			"failed_count", *j.Failed,
			"skipped_count", *j.Skipped,
		)
	})
	if job.Failed != nil {
		res.FailedCount = *job.Failed
	}

	if err != nil {
		r.Log.Error(
			"import requires attention",
			"job_id", id,
			"error", err.Error(),
			"status_url", strings.TrimRight(r.Text.BaseURL, "/")+"/v1/catalogs/imports/"+id,
		)

		return err
	}

	res.Uploaded = len(products)

	return nil
}

// deleteStale deletes stale products from Text and drops each from state once it is gone.
func (r *Runner) deleteStale(ctx context.Context, st *state.State, catalogID string, stale []string, res *Result) error {
	found := catalogID != ""
	if !found {
		r.Log.Warn("no Text catalog; dropping stale products from state (check TEXT_BASIC_AUTH points at the right organization)", "stale_count", len(stale))
	}

	gone := map[string]bool{}

	var errs []error

	for _, id := range stale {
		if found {
			if err := r.Text.DeleteProduct(ctx, catalogID, id); err != nil {
				r.Log.Error("product delete failed", "product_id", id, "error", err.Error())
				errs = append(errs, err)

				continue
			}

			r.Log.Info("product deleted", "product_id", id)
			res.Deleted++
		}

		gone[id] = true
	}

	st.ProductIDs = slices.DeleteFunc(st.ProductIDs, func(id string) bool { return gone[id] })

	return errors.Join(append(errs, state.Save(r.StateFile, *st))...)
}

func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	f, err := os.CreateTemp(dir, ".catalog-*.json")
	if err != nil {
		return err
	}

	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()

		return err
	}

	if err = f.Close(); err != nil {
		return err
	}

	return os.Rename(f.Name(), path)
}
