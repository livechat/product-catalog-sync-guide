package bigcommerce

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
	"github.com/livechat/product-catalog-sync-guide/internal/httpapi"
)

const batchSize = 50

type Client struct {
	BaseURL, StoreHash, Token string
	HTTP                      *http.Client
}

type Summary struct {
	ID             int
	Visible        bool
	Availability   string
	Modified       time.Time
	InventoryLevel int
}

// Invalid is a product that could not be mapped; the sync skips it and continues.
type Invalid struct{ ProductID, Reason string }

func (c *Client) get(ctx context.Context, path string, q url.Values, target any) error {
	u := fmt.Sprintf("%s/stores/%s/%s", strings.TrimRight(c.BaseURL, "/"), url.PathEscape(c.StoreHash), path)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}

	return httpapi.Get(ctx, c.HTTP, u, http.Header{"X-Auth-Token": {c.Token}}, target)
}

type page[T any] struct {
	Data []T `json:"data"`
	Meta struct {
		Pagination struct {
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"pagination"`
	} `json:"meta"`
}

func (c *Client) List(ctx context.Context) ([]Summary, error) {
	type item struct {
		ID             int       `json:"id"`
		Visible        bool      `json:"is_visible"`
		Availability   string    `json:"availability"`
		Modified       time.Time `json:"date_modified"`
		InventoryLevel int       `json:"inventory_level"`
	}

	var (
		out   []Summary
		seen  = map[int]bool{}
		total = -1
	)

	for n := 1; ; n++ {
		var pg page[item]

		q := url.Values{"include_fields": {"id,is_visible,availability,date_modified,inventory_level"}, "limit": {"250"}, "page": {strconv.Itoa(n)}}
		if err := c.get(ctx, "v3/catalog/products", q, &pg); err != nil {
			return nil, err
		}

		if total >= 0 && pg.Meta.Pagination.Total != total {
			return nil, fmt.Errorf("product total changed while listing (%d -> %d)", total, pg.Meta.Pagination.Total)
		}

		total = pg.Meta.Pagination.Total

		for _, i := range pg.Data {
			if seen[i.ID] {
				return nil, fmt.Errorf("product %d listed twice", i.ID)
			}

			seen[i.ID] = true
			out = append(out, Summary(i))
		}

		if n >= pg.Meta.Pagination.TotalPages {
			break
		}
	}

	if len(out) != total {
		return nil, fmt.Errorf("listed %d products, expected %d", len(out), total)
	}

	return out, nil
}

func (c *Client) Fetch(ctx context.Context, ids []int) ([]catalog.Product, []Invalid, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}

	var store struct {
		SecureURL string `json:"secure_url"`
		Currency  string `json:"currency"`
	}
	if err := c.get(ctx, "v2/store", nil, &store); err != nil {
		return nil, nil, err
	}

	if u, err := url.Parse(store.SecureURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, nil, fmt.Errorf("store secure_url is invalid")
	}

	if len(store.Currency) != 3 || store.Currency != strings.ToUpper(store.Currency) {
		return nil, nil, fmt.Errorf("store currency %q is invalid", store.Currency)
	}

	var (
		products []catalog.Product
		invalid  []Invalid
		names    = map[int]string{}
	)

	for start := 0; start < len(ids); start += batchSize {
		batch := ids[start:min(start+batchSize, len(ids))]

		var pg page[bcProduct]

		q := url.Values{"id:in": {joinInts(batch)}, "include": {"variants,images"}, "limit": {"250"}}
		if err := c.get(ctx, "v3/catalog/products", q, &pg); err != nil {
			return nil, nil, err
		}

		if err := c.resolveCategories(ctx, pg.Data, names); err != nil {
			return nil, nil, err
		}

		for _, p := range pg.Data {
			m, err := mapProduct(p, store.SecureURL, store.Currency, names)
			if err != nil {
				invalid = append(invalid, Invalid{ProductID: ProductID(p.ID), Reason: err.Error()})

				continue
			}

			products = append(products, m)
		}
	}

	return products, invalid, nil
}

// resolveCategories fills names with any category IDs of products not cached yet.
func (c *Client) resolveCategories(ctx context.Context, products []bcProduct, names map[int]string) error {
	var missing []int

	for _, p := range products {
		for _, id := range p.Categories {
			if _, ok := names[id]; !ok {
				names[id] = "" // mark requested; unresolved IDs stay empty and are dropped
				missing = append(missing, id)
			}
		}
	}

	for start := 0; start < len(missing); start += 250 {
		var res struct {
			Data []struct {
				ID   int    `json:"category_id"`
				Name string `json:"name"`
			} `json:"data"`
		}

		q := url.Values{"category_id:in": {joinInts(missing[start:min(start+250, len(missing))])}, "limit": {"250"}}
		if err := c.get(ctx, "v3/catalog/trees/categories", q, &res); err != nil {
			return err
		}

		for _, cat := range res.Data {
			names[cat.ID] = cat.Name
		}
	}

	return nil
}

func joinInts(ids []int) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(id)
	}

	return strings.Join(s, ",")
}
