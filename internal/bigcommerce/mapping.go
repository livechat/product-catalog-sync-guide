// Package bigcommerce extracts products through BigCommerce's REST API and maps them to Text's catalog format.
package bigcommerce

import (
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
)

type bcProduct struct {
	ID           int                  `json:"id"`
	Name         string               `json:"name"`
	Description  string               `json:"description"`
	Type         string               `json:"type"`
	SKU          string               `json:"sku"`
	Availability string               `json:"availability"`
	Tracking     string               `json:"inventory_tracking"`
	Inventory    int                  `json:"inventory_level"`
	Categories   []int                `json:"categories"`
	CustomURL    struct{ URL string } `json:"custom_url"`
	Modified     time.Time            `json:"date_modified"`
	Visible      bool                 `json:"is_visible"`
	Variants     []bcVariant          `json:"variants"`
	Images       []bcImage            `json:"images"`
}

type bcVariant struct {
	ID                 int      `json:"id"`
	SKU                string   `json:"sku"`
	Price              *float64 `json:"calculated_price"`
	Inventory          int      `json:"inventory_level"`
	PurchasingDisabled bool     `json:"purchasing_disabled"`
	Options            []struct {
		Name  string `json:"option_display_name"`
		Label string `json:"label"`
	} `json:"option_values"`
}

type bcImage struct {
	URL         string `json:"url_standard"`
	Description string `json:"description"`
	Thumbnail   bool   `json:"is_thumbnail"`
	SortOrder   int    `json:"sort_order"`
}

func ProductID(id int) string { return fmt.Sprintf("bigcommerce-product-%d", id) }

// available reports whether a variant can be bought now: storefront-purchasable product, enabled variant, in stock.
func available(p bcProduct, v bcVariant) bool {
	if (p.Availability != "available" && p.Availability != "preorder") || v.PurchasingDisabled {
		return false
	}

	switch p.Tracking {
	case "product":
		return p.Inventory > 0
	case "variant":
		return v.Inventory > 0
	}

	return true
}

func mapProduct(p bcProduct, secureURL, currency string, categoryNames map[int]string) (catalog.Product, error) {
	out := catalog.Product{
		ID:          ProductID(p.ID),
		Title:       p.Name,
		Description: catalog.PlainText(p.Description),
		Currency:    currency,
		Categories:  []string{},
		Images:      []catalog.Image{},
		Attributes:  []catalog.Attribute{},
		Variants:    []catalog.Variant{},
	}

	u, err := url.JoinPath(secureURL, p.CustomURL.URL)
	if err != nil {
		return out, fmt.Errorf("product %q: invalid url", out.ID)
	}

	out.URL = u

	for _, id := range p.Categories {
		if name := categoryNames[id]; name != "" {
			out.Categories = append(out.Categories, name)
		}
	}

	images := append([]bcImage(nil), p.Images...)
	sort.SliceStable(images, func(i, j int) bool {
		if images[i].Thumbnail != images[j].Thumbnail {
			return images[i].Thumbnail
		}

		return images[i].SortOrder < images[j].SortOrder
	})

	for _, i := range images {
		out.Images = append(out.Images, catalog.Image{URL: i.URL, AltText: i.Description})
	}

	if p.SKU != "" {
		out.Attributes = append(out.Attributes, catalog.Attribute{Key: "sku", Value: p.SKU})
	}

	out.Attributes = append(out.Attributes, catalog.Attribute{Key: "type", Value: p.Type})

	for _, v := range p.Variants {
		cv := catalog.Variant{ID: fmt.Sprintf("bigcommerce-variant-%d", v.ID), SKU: v.SKU, Price: v.Price}
		a := available(p, v)
		cv.Available = &a

		for _, o := range v.Options {
			if cv.Options == nil {
				cv.Options = map[string]string{}
			}

			cv.Options[o.Name] = o.Label
		}

		out.Variants = append(out.Variants, cv)
	}

	return out, catalog.ValidateProduct(out)
}
