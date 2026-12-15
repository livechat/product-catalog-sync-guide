# Keep a BigCommerce catalog in sync with Text

A small Go service, `catalog-sync`, that keeps Text's Product Directory matching a BigCommerce store. It runs a full sync on a timer, a cheaper incremental sync on a shorter timer, and a debounced sync when BigCommerce sends a webhook. Products that are removed, hidden, disabled or invalid in the store are deleted from Text.

This is an educational example for developers to adapt and operate, not a managed connector.

## What it does and does not do

- **Batch sync, not real time.** Changes reach Text after the next run plus Text's indexing time. See [Staleness windows](#staleness-windows).
- One BigCommerce store and its default currency. Multi-store and multi-currency are not supported.
- Price is the variant `calculated_price`: it includes sale prices and price adjustment rules. Customer-group, price-list and channel pricing and tax adjustments are not included.
- Product modifiers are not supported. Variants (options such as size and color) are.
- A product is synced when it is visible and not `disabled`. Preorder counts as available. Out-of-stock variants stay in Text with `available: false`.
- A product that fails validation (for example no description, image or category) is skipped with a warning; the rest of the run continues. If it was uploaded before, it is deleted from Text so the AI Agent does not quote its old price.
- Magento is no longer supported by this example.

## Requirements

Docker with Docker Compose, a BigCommerce store, and a Text account. No Go installation is needed to run it.

## 1. Create BigCommerce API credentials

In the BigCommerce control panel, go to **Settings > API > Store-level API accounts** and create an API account with two read-only OAuth scopes:

| Scope | Used for |
| --- | --- |
| Products: read-only | Listing products, variants, images and categories. |
| Information & settings: read-only | Store currency and storefront URL (`GET /v2/store`). |

Webhooks need no extra scope. Copy the **access token** (shown once) and the **store hash**: the part after `/stores/` in the API path, for example `abc123` in `https://api.bigcommerce.com/stores/abc123/v3/`.

## 2. Create a Text token

Create a personal access token using the [PAT guide](https://www.text.com/docs/authentication/personal-access-tokens). The Product Directory API documents the `accounts--my:ro` scope for all its endpoints, including delete. Build the credential from your account ID and token:

```sh
printf '%s' 'ACCOUNT_ID:PERSONAL_ACCESS_TOKEN' | base64
```

Put the result in `TEXT_BASIC_AUTH`, without the `Basic ` prefix. Use a test Text organization first: this service deletes products from the catalog.

## 3. Configure

```sh
cp .env.example .env
docker compose build
```

Edit `.env`. It is ignored by Git. Empty values fall back to the defaults.

| Variable | Default | Meaning |
| --- | --- | --- |
| `BIGCOMMERCE_STORE_HASH` | | Required. Store hash, lowercase letters and digits. |
| `BIGCOMMERCE_ACCESS_TOKEN` | | Required. API account access token. |
| `BIGCOMMERCE_API_URL` | `https://api.bigcommerce.com` | Change only to point at a test server. |
| `TEXT_BASIC_AUTH` | | Required except for dry runs and `register-webhooks`. `Base64(account_id:personal_access_token)`. |
| `TEXT_PRODUCT_DIRECTORY_URL` | `https://api.text.com/product-directory` | Product Directory API base URL. |
| `TEXT_CATALOG_ID` | | The catalog to sync, a UUID from `GET /v1/catalogs`. Required when the organization has more than one catalog. Empty uses the only catalog, or creates one on the first upload if there is none. |
| `FULL_SYNC_INTERVAL` | `6h` | How often `serve` runs a full sync. |
| `INCREMENTAL_SYNC_INTERVAL` | `15m` | How often `serve` runs an incremental sync. `0` disables it. |
| `WEBHOOK_SECRET` | | Shared secret BigCommerce sends in `X-Webhook-Secret`. Empty disables the webhook endpoint. |
| `WEBHOOK_PUBLIC_URL` | | Public HTTPS base URL, used only by `register-webhooks`; `/webhooks/bigcommerce` is appended. |
| `WEBHOOK_DEBOUNCE` | `60s` | Quiet period after the last webhook before a sync runs. |
| `WEBHOOK_MAX_DELAY` | `5m` | Longest a continuous burst of webhooks can postpone a sync. |
| `LISTEN_ADDR` | `:8080` | Address of the HTTP server. Compose publishes `127.0.0.1:8080:8080`, so changing the port also needs a change to the `ports` mapping in `docker-compose.yml`. |
| `STATE_FILE` | `/app/state/state.json` | Uploaded product IDs, the incremental watermark and the last listed stock level per product. Lives in a Compose volume. |
| `MAX_DELETE_FRACTION` | `0.5` | A sync refuses to delete more than this fraction of the products recorded in state. |
| `HTTP_TIMEOUT` | `30s` | Timeout per API request. |
| `POLL_INTERVAL` | `2s` | How often to poll a Text import job. |
| `IMPORT_TIMEOUT` | `10m` | How long to wait for an import job, counted from upload acceptance. |

HTTPS is required for API base URLs, except loopback HTTP for local tests.

## 4. Preview with a dry run

```sh
docker compose run --rm catalog-sync once full --dry-run
docker compose run --rm --entrypoint cat catalog-sync /app/output/products.json
```

A dry run reads the whole store, maps and validates every eligible product, and writes `/app/output/products.json` in a Compose volume. It makes no Text calls, needs no `TEXT_BASIC_AUTH`, and does not change state. Check titles, prices, `available` flags and the warnings for skipped products (`product skipped`, with `product_id` and reason) against your storefront.

## 5. First full sync

```sh
docker compose run --rm catalog-sync once full
```

This extracts fresh data (it does not upload the preview file), uploads it, polls the import job and deletes nothing on a first run. The log shows the job result:

```json
{"msg":"import queued","job_id":"550e8400-...","product_count":2}
{"msg":"import status","job_id":"550e8400-...","status":"done","total":2,"indexed_count":2,"failed_count":0,"skipped_count":0}
{"msg":"sync complete","mode":"full","uploaded_count":2,"invalid_count":0,"deleted_count":0}
```

Text's Product Directory API has no endpoint to read a single product back. Confirm the result in the Text app, or ask the AI Agent about a product's price or stock.

`once incremental` runs one incremental sync the same way. `once` refuses to run while `serve` is running (`serve is running; stop it first`); stop it with `docker compose stop catalog-sync`.

## 6. Run the service

```sh
docker compose up -d
docker compose logs -f catalog-sync
```

`serve` runs a full sync at startup, then on `FULL_SYNC_INTERVAL` and `INCREMENTAL_SYNC_INTERVAL`, and serves `POST /webhooks/bigcommerce` and `GET /healthz` on `LISTEN_ADDR`. Only one sync runs at a time; triggers that arrive during a run merge into one follow-up run. Compose uses `restart: unless-stopped`, so a misconfigured `.env` makes the container restart in a loop: check `docker compose logs`.

## 7. Webhooks

Webhooks make changes appear within about a minute instead of waiting for a timer. BigCommerce must reach the service over public HTTPS. For a walkthrough, use a Cloudflare quick tunnel:

1. Start the service: `docker compose up -d`.
2. Start a tunnel: `cloudflared tunnel --url http://localhost:8080`. It prints an `https://…trycloudflare.com` URL.
3. In `.env`, set `WEBHOOK_PUBLIC_URL` to that URL and `WEBHOOK_SECRET` to a long random string. Restart the service to load the secret: `docker compose up -d --force-recreate`.
4. Register the hooks: `docker compose run --rm catalog-sync register-webhooks`.

`register-webhooks` subscribes to `store/product/created`, `store/product/updated`, `store/product/deleted`, `store/product/inventory/updated` and `store/sku/inventory/updated`. It is idempotent: hooks already pointing at your URL are updated (re-enabled, with the current secret), missing ones are created, and hooks for other destinations are reported and left alone.

- Quick tunnels get a new URL on every restart. Update `WEBHOOK_PUBLIC_URL` and rerun `register-webhooks`. Production needs a stable HTTPS URL on port 443.
- BigCommerce retries failed deliveries for 48 hours, then disables the hook. Rerunning `register-webhooks` reactivates it. Missed webhooks are covered by the incremental and full syncs.
- Webhook payloads carry only IDs, so each event triggers a fetch of the affected products. Requests without the correct `X-Webhook-Secret` get 401.

## Staleness windows

How long Text can lag behind the store, with the defaults. "Indexing" is the time Text needs to index an import after the job is accepted.

| Mode | Window | Default |
| --- | --- | --- |
| Full | `FULL_SYNC_INTERVAL` + run time + indexing | about 6 h |
| Incremental | `INCREMENTAL_SYNC_INTERVAL` + run time + indexing | about 15 min |
| Webhook | `WEBHOOK_DEBOUNCE` (up to `WEBHOOK_MAX_DELAY` in a burst) + run time + indexing | about 1 min |

Incremental sync selects products whose `date_modified` changed or whose product-level `inventory_level` differs from the last run, because a stock edit does not always change `date_modified`. Stock moving between variants while the product's total stays the same is caught only by the next webhook or full sync. Deletions are processed on every run that reads the store completely, even when the upload fails; they are skipped only when reading the store fails or the safety guard refuses. See [technical notes](docs/technical-notes.md).

## Deletion rules and the safety guard

A product is deleted from Text when it is in state (this service uploaded it) but is no longer eligible: deleted, hidden (`is_visible` false), `availability` `disabled`, or failing validation. Deletes are one call per product and idempotent.

The sync never deletes because extraction failed: a listing error stops the run before any change. It also refuses to delete when no eligible product is left but state is not empty, or when the deletions would exceed `MAX_DELETE_FRACTION` of state. The run then logs `refusing mass deletion`, still uploads changes, and fails. Under `serve` it keeps running and logs the error each run. If the removals are genuine, stop `serve`, run `docker compose run --rm catalog-sync once full --allow-mass-delete`, and start `serve` again.

## State and first run

State is the only record of what this service uploaded: product IDs plus the watermark of the last successful sync and the stock levels it listed. On the first run (no state file) nothing is deleted, so products that came into Text from another source are left alone. State lives in the `catalog-state` volume. If you lose it, the next run starts over as a first run and rebuilds state from the products still eligible, so products removed from the store before the loss stay in Text until you delete them by hand. Only products uploaded by this service are ever deleted. `docker compose down --volumes` removes it.

State also records the Text catalog it belongs to. If `TEXT_CATALOG_ID` or `TEXT_BASIC_AUTH` later points at another catalog, every run stops with `the state file belongs to another Text catalog` before changing anything. Set the old catalog back, or delete the state volume (`docker compose down -v`) to fill the new catalog with a full upload; products already in the old catalog stay there.

## Logs, exit codes and failures

Logs are JSON on stderr. Each import logs `job_id`, `status`, `total`, `indexed_count`, `failed_count` and `skipped_count`; sync summaries log `uploaded_count`, `invalid_count` and `deleted_count`.

`once` exits `0` on success and `1` on any error: invalid configuration, API or network error, import job `failed`, `failed_count` above zero, timeout, refused mass deletion. A partial import can already have changed Text. `serve` logs `sync failed` and retries on the next timer; the watermark does not advance, so the same changes are retried.

Uploads are never blindly retried. Product IDs are written to state before the upload is sent, so a product that reached Text after a lost response can still be deleted later. If the upload outcome is unknown or polling times out, the log carries the `job_id` (when known) and a status URL; check the [import status endpoint](https://www.text.com/docs/api/product-directory/catalog/check-import-status). `once` exits nonzero and leaves it to you; `serve` re-sends the same window on its next run. This is safe because imports merge: re-sending a product updates or skips it.

## Development

The code requires Go 1.27; Docker and CI use Go 1.27.3. There are no third-party Go dependencies.

```sh
go test -race ./...
go vet ./...
```

Native execution reads the environment and does **not** load `.env`. Export your configuration first, and set `STATE_FILE` to a writable path:

```sh
export STATE_FILE=./state/state.json
go run ./cmd/catalog-sync once full --dry-run --output output/products.json
```

See the [technical notes](docs/technical-notes.md) and [testing instructions](docs/testing.md). The [MIT license](LICENSE) applies.
