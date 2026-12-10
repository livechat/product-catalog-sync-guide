// Package webhook receives BigCommerce webhook events and debounces them into sync triggers.
package webhook

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxBody = 64 << 10

type payload struct {
	Scope string `json:"scope"`
	Data  struct {
		ID        int `json:"id"`
		Inventory struct {
			ProductID int `json:"product_id"`
		} `json:"inventory"`
	} `json:"data"`
}

// Handler authenticates the request via X-Webhook-Secret and reports the affected
// product (or a full-sync request) through notify. It answers 200 to any
// authenticated request so BigCommerce does not retry or deactivate the hook.
func Handler(secret string, notify func(productID int, full bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Webhook-Secret")), []byte(secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		var p payload
		if err != nil || json.Unmarshal(body, &p) != nil {
			notify(0, true)
		} else if id := p.Data.Inventory.ProductID; id > 0 {
			notify(id, false)
		} else if strings.HasPrefix(p.Scope, "store/product/") && p.Data.ID > 0 {
			notify(p.Data.ID, false)
		} else {
			notify(0, true)
		}
		w.WriteHeader(http.StatusOK)
	})
}

// Debouncer batches Add calls: it fires after a quiet period or a max delay since
// the batch's first Add, whichever comes first.
type Debouncer struct {
	quiet, max time.Duration
	fire       func(ids []int, full bool)

	mu           sync.Mutex
	ids          map[int]struct{}
	full         bool
	quietT, maxT *time.Timer
	stopped      bool
}

func NewDebouncer(quiet, max time.Duration, fire func(ids []int, full bool)) *Debouncer {
	return &Debouncer{quiet: quiet, max: max, fire: fire}
}

func (d *Debouncer) Add(productID int, full bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	if d.ids == nil {
		d.ids = map[int]struct{}{}
		d.maxT = time.AfterFunc(d.max, d.flush)
	}
	if productID > 0 {
		d.ids[productID] = struct{}{}
	}
	d.full = d.full || full
	if d.quietT != nil {
		d.quietT.Stop()
	}
	d.quietT = time.AfterFunc(d.quiet, d.flush)
}

func (d *Debouncer) flush() {
	d.mu.Lock()
	if d.stopped || d.ids == nil {
		d.mu.Unlock()
		return
	}
	ids := make([]int, 0, len(d.ids))
	for id := range d.ids {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	full := d.full
	d.quietT.Stop()
	d.maxT.Stop()
	d.ids, d.full, d.quietT, d.maxT = nil, false, nil, nil
	d.mu.Unlock()
	d.fire(ids, full) // outside the lock so fire may call Add
}

func (d *Debouncer) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = true
	if d.quietT != nil {
		d.quietT.Stop()
	}
	if d.maxT != nil {
		d.maxT.Stop()
	}
}
