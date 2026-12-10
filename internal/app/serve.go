package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/catalogsync"
	"github.com/livechat/product-catalog-sync-guide/internal/config"
	"github.com/livechat/product-catalog-sync-guide/internal/state"
	"github.com/livechat/product-catalog-sync-guide/internal/webhook"
)

// queue holds at most one pending run; triggers arriving during a run merge into it.
type queue struct {
	mu      sync.Mutex
	pending *catalogsync.Request
	signal  chan struct{}
}

func newQueue() *queue { return &queue{signal: make(chan struct{}, 1)} }

// push merges req into the pending run: Full wins, otherwise product IDs are unioned.
func (q *queue) push(req catalogsync.Request) {
	q.mu.Lock()
	switch {
	case q.pending == nil:
		req.ProductIDs = slices.Clone(req.ProductIDs)
		q.pending = &req
	case q.pending.Mode == catalogsync.Full || req.Mode == catalogsync.Full:
		q.pending = &catalogsync.Request{Mode: catalogsync.Full}
	default:
		q.pending.ProductIDs = slices.Compact(slices.Sorted(slices.Values(append(q.pending.ProductIDs, req.ProductIDs...))))
	}
	q.mu.Unlock()

	select {
	case q.signal <- struct{}{}:
	default:
	}
}

func (q *queue) pop() (catalogsync.Request, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.pending == nil {
		return catalogsync.Request{}, false
	}

	req := *q.pending
	q.pending = nil

	return req, true
}

// serve owns ln. It returns nil when ctx is cancelled; failed syncs are logged and retried on the timers.
func serve(ctx context.Context, cfg config.Config, ln net.Listener, log *slog.Logger) error {
	defer ln.Close()

	unlock, err := state.Lock(cfg.StateFile)
	if err != nil {
		return err
	}
	defer unlock()

	runner := newRunner(cfg, log)
	q := newQueue()
	q.push(catalogsync.Request{Mode: catalogsync.Full})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	if cfg.WebhookSecret != "" {
		d := webhook.NewDebouncer(cfg.WebhookDebounce, cfg.WebhookMaxDelay, func(ids []int, full bool) {
			if full {
				q.push(catalogsync.Request{Mode: catalogsync.Full})
			} else {
				q.push(catalogsync.Request{Mode: catalogsync.Incremental, ProductIDs: ids})
			}
		})
		defer d.Stop()
		mux.Handle("/webhooks/bigcommerce", webhook.Handler(cfg.WebhookSecret, d.Add))
	} else {
		log.Info("WEBHOOK_SECRET is not set; webhook mode is disabled")
	}

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)

	go func() { served <- srv.Serve(ln) }()

	full := time.NewTicker(cfg.FullInterval)
	defer full.Stop()

	var incremental <-chan time.Time
	if cfg.IncrementalInterval > 0 {
		t := time.NewTicker(cfg.IncrementalInterval)
		defer t.Stop()
		incremental = t.C
	}

	log.Info("serving", "addr", ln.Addr().String())

	for {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := srv.Shutdown(shutdownCtx); err != nil {
				log.Warn("http shutdown", "error", err.Error())
			}

			log.Info("stopped")

			return nil
		case err := <-served:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}

			return fmt.Errorf("http server: %w", err)
		case <-full.C:
			q.push(catalogsync.Request{Mode: catalogsync.Full})
		case <-incremental:
			q.push(catalogsync.Request{Mode: catalogsync.Incremental})
		case <-q.signal:
			// One worker: the run blocks this loop, while webhooks and ticks keep merging into the queue.
			if req, ok := q.pop(); ok {
				if _, err := runner.Run(ctx, req); err != nil {
					log.Error("sync failed", "mode", string(req.Mode), "product_count", len(req.ProductIDs), "error", err.Error())
				}
			}
		}
	}
}
