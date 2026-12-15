package config

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BigCommerceURL, StoreHash, AccessToken, TextURL, TextAuth, TextCatalogID, WebhookSecret, WebhookPublicURL, ListenAddr, StateFile string

	HTTPTimeout, PollInterval, ImportTimeout, FullInterval, IncrementalInterval, WebhookDebounce, WebhookMaxDelay time.Duration

	MaxDeleteFraction float64
}

var (
	storeHash   = regexp.MustCompile(`^[a-z0-9]+$`)
	catalogUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Load reads the environment; requireText is false for runs that never contact Text (dry run, webhook registration).
func Load(requireText bool) (Config, error) {
	c := Config{
		BigCommerceURL:   env("BIGCOMMERCE_API_URL", "https://api.bigcommerce.com"),
		StoreHash:        os.Getenv("BIGCOMMERCE_STORE_HASH"),
		AccessToken:      os.Getenv("BIGCOMMERCE_ACCESS_TOKEN"),
		TextURL:          env("TEXT_PRODUCT_DIRECTORY_URL", "https://api.text.com/product-directory"),
		TextAuth:         os.Getenv("TEXT_BASIC_AUTH"),
		TextCatalogID:    os.Getenv("TEXT_CATALOG_ID"),
		WebhookSecret:    os.Getenv("WEBHOOK_SECRET"),
		WebhookPublicURL: os.Getenv("WEBHOOK_PUBLIC_URL"),
		ListenAddr:       env("LISTEN_ADDR", ":8080"),
		StateFile:        env("STATE_FILE", "/app/state/state.json"),
	}
	if err := baseURL(c.BigCommerceURL); err != nil {
		return c, fmt.Errorf("BIGCOMMERCE_API_URL: %w", err)
	}

	if !storeHash.MatchString(c.StoreHash) {
		return c, fmt.Errorf("BIGCOMMERCE_STORE_HASH is required and must contain only lowercase letters and digits")
	}

	if c.AccessToken == "" || strings.ContainsAny(c.AccessToken, "\r\n") {
		return c, fmt.Errorf("BIGCOMMERCE_ACCESS_TOKEN is required and must be a single line")
	}

	for _, d := range []struct {
		key, def  string
		target    *time.Duration
		allowZero bool
	}{
		{"HTTP_TIMEOUT", "30s", &c.HTTPTimeout, false},
		{"POLL_INTERVAL", "2s", &c.PollInterval, false},
		{"IMPORT_TIMEOUT", "10m", &c.ImportTimeout, false},
		{"FULL_SYNC_INTERVAL", "6h", &c.FullInterval, false},
		{"INCREMENTAL_SYNC_INTERVAL", "15m", &c.IncrementalInterval, true},
		{"WEBHOOK_DEBOUNCE", "60s", &c.WebhookDebounce, false},
		{"WEBHOOK_MAX_DELAY", "5m", &c.WebhookMaxDelay, false},
	} {
		v, err := time.ParseDuration(env(d.key, d.def))
		if err != nil || v < 0 || (v == 0 && !d.allowZero) {
			return c, fmt.Errorf("%s must be a positive duration", d.key)
		}

		*d.target = v
	}

	f, err := strconv.ParseFloat(env("MAX_DELETE_FRACTION", "0.5"), 64)
	if err != nil || !(f > 0 && f <= 1) {
		return c, fmt.Errorf("MAX_DELETE_FRACTION must be greater than 0 and at most 1")
	}

	c.MaxDeleteFraction = f

	if requireText {
		if err = baseURL(c.TextURL); err != nil {
			return c, fmt.Errorf("TEXT_PRODUCT_DIRECTORY_URL: %w", err)
		}

		raw, e := base64.StdEncoding.DecodeString(c.TextAuth)
		account, token, ok := strings.Cut(string(raw), ":")
		if e != nil || !ok || account == "" || token == "" {
			return c, fmt.Errorf("TEXT_BASIC_AUTH must be Base64(account_id:personal_access_token)")
		}

		if c.TextCatalogID != "" && !catalogUUID.MatchString(c.TextCatalogID) {
			return c, fmt.Errorf("TEXT_CATALOG_ID must be a catalog UUID from GET /v1/catalogs")
		}
	}

	return c, nil
}

// ValidateWebhookRegistration checks the settings only register-webhooks needs.
func (c Config) ValidateWebhookRegistration() error {
	if c.WebhookSecret == "" || strings.ContainsAny(c.WebhookSecret, "\r\n") {
		return fmt.Errorf("WEBHOOK_SECRET is required and must be a single line")
	}

	if u, err := url.Parse(c.WebhookPublicURL); err != nil || u.Scheme != "https" || baseURL(c.WebhookPublicURL) != nil {
		return fmt.Errorf("WEBHOOK_PUBLIC_URL must be a public HTTPS base URL without credentials, query or fragment")
	}

	return nil
}

func baseURL(s string) error {
	u, e := url.Parse(s)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("must be an HTTPS base URL without credentials, query or fragment")
	}

	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")) {
		return fmt.Errorf("HTTPS required (HTTP is allowed only on loopback for local tests)")
	}

	return nil
}

// env treats an empty value as unset, so a blank line in .env keeps the default.
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}

	return d
}
