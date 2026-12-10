package catalog

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRequiredFieldsAndUniqueIDs(t *testing.T) {
	data, err := os.ReadFile("../../testdata/bigcommerce-products.json")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		mutate func([]Product)
		want   string
	}{
		{
			"description",
			func(p []Product) {
				p[0].Description = ""
			},
			"description",
		},
		{
			"images",
			func(p []Product) {
				p[0].Images = nil
			},
			"images",
		},
		{
			"categories",
			func(p []Product) {
				p[0].Categories = nil
			},
			"categories",
		},
		{
			"attributes",
			func(p []Product) {
				p[0].Attributes = nil
			},
			"attributes",
		},
		{
			"variants",
			func(p []Product) {
				p[0].Variants = nil
			},
			"variants",
		},
		{
			"missing price",
			func(p []Product) {
				p[1].Variants[1].Price = nil
			},
			"price",
		},
		{
			"missing availability",
			func(p []Product) {
				p[1].Variants[1].Available = nil
			},
			"availability",
		},
		{
			"negative price",
			func(p []Product) {
				x := -1.
				p[0].Variants[0].Price = &x
			},
			"price",
		},
		{
			"duplicate product",
			func(p []Product) {
				p[1].ID = p[0].ID
			},
			"unique id",
		},
		{
			"duplicate variant",
			func(p []Product) {
				p[1].Variants[0].ID = p[0].Variants[0].ID
			},
			"duplicate id",
		},
		{
			"invalid URL",
			func(p []Product) {
				p[0].URL = "javascript:alert(1)"
			},
			"url",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p []Product
			if err := json.Unmarshal(data, &p); err != nil {
				t.Fatal(err)
			}

			tc.mutate(p)
			if err := Validate(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %s, got %v", tc.want, err)
			}
		})
	}
}

func validProduct(t *testing.T) Product {
	t.Helper()

	data, err := os.ReadFile("../../testdata/bigcommerce-products.json")
	if err != nil {
		t.Fatal(err)
	}

	var products []Product
	if err := json.Unmarshal(data, &products); err != nil {
		t.Fatal(err)
	}

	return products[0]
}

func TestValidateProductRejectsMissingImages(t *testing.T) {
	p := validProduct(t)
	p.Images = nil

	if err := ValidateProduct(p); err == nil || !strings.Contains(err.Error(), "images") {
		t.Fatalf("got %v, want images error", err)
	}
}

func TestValidateProductAcceptsValid(t *testing.T) {
	if err := ValidateProduct(validProduct(t)); err != nil {
		t.Fatal(err)
	}
}

func TestValidateProductRejectsDuplicateVariantIDs(t *testing.T) {
	p := validProduct(t)
	p.Variants = append(p.Variants, p.Variants[0])

	if err := ValidateProduct(p); err == nil || !strings.Contains(err.Error(), "duplicate id") {
		t.Fatalf("got %v, want duplicate id error", err)
	}
}

func TestPlainText(t *testing.T) {
	if got := PlainText("<p>Blue &amp; <b>soft</b></p>"); got != "Blue & soft" {
		t.Fatalf("got %q", got)
	}
}
