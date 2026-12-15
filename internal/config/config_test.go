package config

import (
	"testing"
	"time"
)

var keys = []string{
	"BIGCOMMERCE_API_URL", "BIGCOMMERCE_STORE_HASH", "BIGCOMMERCE_ACCESS_TOKEN",
	"TEXT_PRODUCT_DIRECTORY_URL", "TEXT_BASIC_AUTH", "TEXT_CATALOG_ID", "WEBHOOK_SECRET", "WEBHOOK_PUBLIC_URL",
	"LISTEN_ADDR", "STATE_FILE", "HTTP_TIMEOUT", "POLL_INTERVAL", "IMPORT_TIMEOUT",
	"FULL_SYNC_INTERVAL", "INCREMENTAL_SYNC_INTERVAL", "WEBHOOK_DEBOUNCE", "WEBHOOK_MAX_DELAY",
	"MAX_DELETE_FRACTION",
}

func setRequired(t *testing.T) {
	t.Helper()
	for _, k := range keys {
		t.Setenv(k, "")
	}

	t.Setenv("BIGCOMMERCE_STORE_HASH", "abc123")
	t.Setenv("BIGCOMMERCE_ACCESS_TOKEN", "synthetic-token")
}

func TestBaseURLs(t *testing.T) {
	for _, s := range []string{
		"https://shop.example.com/subdir",
		"http://127.0.0.1:4900/bigcommerce",
		"http://localhost:1234",
	} {
		if err := baseURL(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}

	for _, s := range []string{
		"",
		"http://shop.example.com",
		"https://user:secret@example.com",
		"https://example.com?q=secret",
		"https://example.com#x",
	} {
		if err := baseURL(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	setRequired(t)

	c, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}

	want := Config{
		BigCommerceURL:      "https://api.bigcommerce.com",
		StoreHash:           "abc123",
		AccessToken:         "synthetic-token",
		TextURL:             "https://api.text.com/product-directory",
		ListenAddr:          ":8080",
		StateFile:           "/app/state/state.json",
		HTTPTimeout:         30 * time.Second,
		PollInterval:        2 * time.Second,
		ImportTimeout:       10 * time.Minute,
		FullInterval:        6 * time.Hour,
		IncrementalInterval: 15 * time.Minute,
		WebhookDebounce:     60 * time.Second,
		WebhookMaxDelay:     5 * time.Minute,
		MaxDeleteFraction:   0.5,
	}
	if c != want {
		t.Fatalf("got %+v\nwant %+v", c, want)
	}

	if _, err := Load(true); err == nil {
		t.Fatal("missing TEXT_BASIC_AUTH accepted")
	}
}

func TestLoadRejects(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"BIGCOMMERCE_STORE_HASH", "ab/c"},
		{"BIGCOMMERCE_STORE_HASH", ""},
		{"BIGCOMMERCE_ACCESS_TOKEN", "tok\nen"},
		{"BIGCOMMERCE_ACCESS_TOKEN", ""},
		{"BIGCOMMERCE_API_URL", "http://api.bigcommerce.com"},
		{"MAX_DELETE_FRACTION", "0"},
		{"MAX_DELETE_FRACTION", "1.5"},
		{"MAX_DELETE_FRACTION", "NaN"},
		{"FULL_SYNC_INTERVAL", "0"},
		{"INCREMENTAL_SYNC_INTERVAL", "-1m"},
		{"WEBHOOK_DEBOUNCE", "soon"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			setRequired(t)
			t.Setenv(tc.key, tc.value)
			if _, err := Load(false); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestTextCatalogID(t *testing.T) {
	setRequired(t)
	t.Setenv("TEXT_BASIC_AUTH", "YWNjOnBhdA==")

	t.Setenv("TEXT_CATALOG_ID", "123e4567-e89b-12d3-a456-426614174000")
	if c, err := Load(true); err != nil || c.TextCatalogID != "123e4567-e89b-12d3-a456-426614174000" {
		t.Fatalf("got %q %v", c.TextCatalogID, err)
	}

	t.Setenv("TEXT_CATALOG_ID", "not-a-uuid")
	if _, err := Load(true); err == nil {
		t.Fatal("invalid TEXT_CATALOG_ID accepted")
	}
}

func TestIncrementalZeroDisables(t *testing.T) {
	setRequired(t)
	t.Setenv("INCREMENTAL_SYNC_INTERVAL", "0")

	c, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}

	if c.IncrementalInterval != 0 {
		t.Fatalf("got %v", c.IncrementalInterval)
	}
}

func TestWebhookRegistration(t *testing.T) {
	c := Config{WebhookSecret: "s3cret", WebhookPublicURL: "https://sync.example.com"}
	if err := c.ValidateWebhookRegistration(); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []Config{
		{WebhookSecret: "s3cret"},
		{WebhookSecret: "s3cret", WebhookPublicURL: "http://127.0.0.1:8080"},
		{WebhookPublicURL: "https://sync.example.com"},
	} {
		if err := bad.ValidateWebhookRegistration(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
