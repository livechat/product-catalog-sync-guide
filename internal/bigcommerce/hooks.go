package bigcommerce

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/livechat/product-catalog-sync-guide/internal/httpapi"
)

var WebhookScopes = []string{
	"store/product/created",
	"store/product/updated",
	"store/product/deleted",
	"store/product/inventory/updated",
	"store/sku/inventory/updated",
}

type HookResult struct{ Scope, Action string }

// RegisterWebhooks creates or reactivates one hook per scope at destination.
// Hooks at our destination are updated (BigCommerce deactivates failing hooks);
// hooks for other destinations are reported and left alone.
func (c *Client) RegisterWebhooks(ctx context.Context, destination, secret string) ([]HookResult, error) {
	base := fmt.Sprintf("%s/stores/%s/v3/hooks", strings.TrimRight(c.BaseURL, "/"), url.PathEscape(c.StoreHash))
	hdr := http.Header{"X-Auth-Token": {c.Token}}

	type hook struct {
		ID          int    `json:"id"`
		Scope       string `json:"scope"`
		Destination string `json:"destination"`
	}

	const (
		limit    = 250
		maxPages = 100
	)

	var all []hook

	for n := 1; ; n++ {
		if n > maxPages {
			return nil, fmt.Errorf("list webhooks: more than %d pages", maxPages)
		}

		var pg struct {
			Data []hook `json:"data"`
			Meta struct {
				Pagination struct {
					TotalPages int `json:"total_pages"`
				} `json:"pagination"`
			} `json:"meta"`
		}

		if err := httpapi.Get(ctx, c.HTTP, fmt.Sprintf("%s?page=%d&limit=%d", base, n, limit), hdr, &pg); err != nil {
			return nil, fmt.Errorf("list webhooks: %w", err)
		}

		all = append(all, pg.Data...)

		if tp := pg.Meta.Pagination.TotalPages; tp > 0 {
			if n >= tp {
				break
			}
		} else if len(pg.Data) < limit {
			break
		}
	}

	var res []HookResult

	for _, scope := range WebhookScopes {
		ours := 0

		for _, h := range all {
			if h.Scope != scope {
				continue
			}

			if h.Destination != destination {
				res = append(res, HookResult{scope, "other-destination"})

				continue
			}

			body := map[string]any{"is_active": true, "headers": map[string]string{"X-Webhook-Secret": secret}}
			if err := httpapi.Send(ctx, c.HTTP, http.MethodPut, fmt.Sprintf("%s/%d", base, h.ID), hdr, body, nil); err != nil {
				return nil, fmt.Errorf("update webhook %s: %w", scope, err)
			}

			ours++

			res = append(res, HookResult{scope, "updated"})
		}

		if ours > 0 {
			continue
		}

		body := map[string]any{"scope": scope, "destination": destination, "is_active": true, "headers": map[string]string{"X-Webhook-Secret": secret}}
		if err := httpapi.Send(ctx, c.HTTP, http.MethodPost, base, hdr, body, nil); err != nil {
			return nil, fmt.Errorf("create webhook %s: %w", scope, err)
		}

		res = append(res, HookResult{scope, "created"})
	}

	return res, nil
}
