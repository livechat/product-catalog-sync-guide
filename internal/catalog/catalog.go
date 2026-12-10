// Package catalog defines the JSON accepted by Text's catalog import endpoint.
package catalog

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"strings"
)

const MaxFileSize = 50_000_000 // Conservative decimal interpretation of the documented 50 MB limit.

type Product struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	URL         string      `json:"url"`
	Currency    string      `json:"currency"`
	Categories  []string    `json:"categories"`
	Images      []Image     `json:"images"`
	Attributes  []Attribute `json:"attributes"`
	Variants    []Variant   `json:"variants"`
}

type Image struct {
	URL     string `json:"url"`
	AltText string `json:"alt_text,omitempty"`
}

type Attribute struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type Variant struct {
	ID        string            `json:"id"`
	Title     string            `json:"title,omitempty"`
	SKU       string            `json:"sku,omitempty"`
	Options   map[string]string `json:"options,omitempty"`
	Available *bool             `json:"available"`
	Price     *float64          `json:"price"`
}

func Validate(products []Product) error {
	ids := map[string]bool{}
	variants := map[string]bool{}

	for _, p := range products {
		if ids[p.ID] {
			return fmt.Errorf("product %q: invalid or missing unique id", p.ID)
		}

		ids[p.ID] = true

		if err := ValidateProduct(p); err != nil {
			return err
		}

		for _, v := range p.Variants {
			if variants[v.ID] {
				return fmt.Errorf("product %q variant %q: missing or duplicate id", p.ID, v.ID)
			}

			variants[v.ID] = true
		}
	}

	return nil
}

// ValidateProduct checks one product, including variant ID uniqueness within it.
func ValidateProduct(p Product) error {
	seen := map[string]bool{}
	fail := func(field string) error {
		return fmt.Errorf("product %q: invalid or missing %s", p.ID, field)
	}
	if strings.TrimSpace(p.ID) == "" {
		return fail("unique id")
	}

	for field, value := range map[string]string{"title": p.Title, "description": p.Description} {
		if strings.TrimSpace(value) == "" {
			return fail(field)
		}
	}

	if !publicURL(p.URL) {
		return fail("url")
	}

	if len(p.Currency) != 3 || strings.Trim(p.Currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return fail("currency (three uppercase letters)")
	}

	if len(p.Categories) == 0 {
		return fail("categories")
	}

	for _, v := range p.Categories {
		if strings.TrimSpace(v) == "" {
			return fail("category name")
		}
	}

	if len(p.Images) == 0 {
		return fail("images")
	}

	for _, i := range p.Images {
		if !publicURL(i.URL) {
			return fail("image URL")
		}
	}

	if len(p.Attributes) == 0 {
		return fail("attributes")
	}

	for _, a := range p.Attributes {
		if strings.TrimSpace(a.Key) == "" || strings.TrimSpace(a.Value) == "" {
			return fail("attribute key/value")
		}
	}

	if len(p.Variants) == 0 {
		return fail("variants")
	}

	for _, v := range p.Variants {
		if strings.TrimSpace(v.ID) == "" || seen[v.ID] {
			return fmt.Errorf("product %q variant %q: missing or duplicate id", p.ID, v.ID)
		}

		seen[v.ID] = true
		if v.Available == nil {
			return fmt.Errorf("product %q variant %q: missing availability", p.ID, v.ID)
		}

		if v.Price == nil || *v.Price < 0 || math.IsNaN(*v.Price) || math.IsInf(*v.Price, 0) {
			return fmt.Errorf("product %q variant %q: invalid or missing price", p.ID, v.ID)
		}

		for k, val := range v.Options {
			if strings.TrimSpace(k) == "" || strings.TrimSpace(val) == "" {
				return fmt.Errorf("product %q variant %q: invalid option", p.ID, v.ID)
			}
		}
	}

	return nil
}

var tags = regexp.MustCompile(`<[^>]*>`)

// PlainText strips HTML tags, decodes entities and collapses whitespace.
func PlainText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(s, " "))), " ")
}

func publicURL(s string) bool {
	u, e := url.Parse(s)

	return e == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

func Encode(products []Product) ([]byte, error) {
	if err := Validate(products); err != nil {
		return nil, err
	}

	b, err := json.MarshalIndent(products, "", "  ")
	if err != nil {
		return nil, err
	}

	if len(b) > MaxFileSize {
		return nil, fmt.Errorf("catalog exceeds %d bytes; chunking is not supported by this example", MaxFileSize)
	}

	return b, nil
}
