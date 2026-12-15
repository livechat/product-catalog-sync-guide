# BigCommerce catalog sync: technical notes

Handover notes for the technical writer producing the use-case guide. They describe what the service calls, what was verified against the BigCommerce and Text documentation on 2026-12-09, the constraints that shape the behaviour, and the staleness window of each mode. Results from a live sandbox run on 2026-12-09 are in [Verification](#verification).

## Overview

`catalog-sync` reads products from a BigCommerce store and keeps Text's Product Directory matching them. One process runs a full sync on a timer, an incremental sync on a shorter timer, and an HTTP endpoint for BigCommerce webhooks that triggers a debounced sync. All modes use one algorithm and differ only in which products they re-send. Setup is in the [README](../README.md).

## BigCommerce endpoints and scopes

Base URL `https://api.bigcommerce.com/stores/{store_hash}`, header `X-Auth-Token`.

| Endpoint | Used for | Scope |
| --- | --- | --- |
| `GET /v3/catalog/products` with `include_fields=id,is_visible,availability,date_modified,inventory_level`, `limit=250`, `page` | Listing the store: eligibility and change detection. Total and page count come from `meta.pagination`. | Products read-only (`store_v2_products_read_only`) |
| `GET /v3/catalog/products` with `id:in`, `include=variants,images` | Fetching changed products, 50 IDs per request. | Products read-only |
| `GET /v3/catalog/trees/categories?category_id:in=...` | Category IDs to names, cached per run. | Products read-only |
| `GET /v2/store` | `currency` and `secure_url`, read each run that fetches products. | Information & settings read-only (`store_v2_information_read_only`) |
| `GET /v3/hooks`, `POST /v3/hooks`, `PUT /v3/hooks/{id}` | `register-webhooks`. | None beyond the above |

The service uses two read-only scopes. It never writes to the store.

## Text endpoints and scopes

Base URL `https://api.text.com/product-directory`, header `Authorization: Basic base64(account_id:PAT)`.

| Endpoint | Used for |
| --- | --- |
| `POST /v1/catalogs/{catalog_id}/imports` | Upload `products.json` (multipart `file`) into one catalog. Returns `202` and a `job_id`; `404` if the catalog does not exist. |
| `GET /v1/catalogs/imports/{job_id}` | Poll status: `pending`, `processing`, `done`, `failed`, with `total`, `indexed_count`, `failed_count`, `skipped_count`. No per-product errors. |
| `GET /v1/catalogs` | Find the catalog ID (`[{"id": ...}]`) when `TEXT_CATALOG_ID` is not set. The sync uses the only catalog and stops with an error if there are several. |
| `POST /v1/catalogs` | Create a catalog when the organization has none, before the first upload. Returns `201` and `catalog_id`. Sent once, never retried. |
| `DELETE /v1/catalogs/{catalog_id}/products/{product_id}` | Delete one product. Idempotent: 200 when already gone. |

The documentation lists scope `accounts--my:ro` for every endpoint, DELETE included. 2026-12-09, Text test organization: the PAT used for the run uploaded, read import status and deleted products.

Constraints:

- **Imports merge.** Products in the file are updated or added, unchanged ones count as `skipped_count`, and products missing from the file stay. An incremental upload is therefore safe, and deletion is a separate step. Not verified: whether an update replaces a product's variant list, so that a variant removed in BigCommerce disappears from Text.
- There is no bulk delete, no list-products endpoint and no single-product read. The service remembers the IDs it uploaded in its state file, and deletes only those. 2026-12-09, sandbox: DELETE with the uploaded `bigcommerce-product-{id}` removed the product, and the catalog's `product_count` dropped by one.
- An organization can have many catalogs (changelog, 2026-12-10). The older `POST /v1/catalogs/imports` without a catalog ID is deprecated and returns `422 catalog_id_required` once there is more than one catalog, and the new upload no longer creates a catalog. Set `TEXT_CATALOG_ID` whenever the organization has, or may get, a second catalog.
- State is bound to one catalog: it records the catalog ID, and a run whose resolved catalog differs stops before any upload or delete. Without this, switching catalogs would delete leftovers in the new catalog, leave the old one untouched, and fill the new one only with changed products until the next full sync. State written before the ID was recorded adopts the catalog it resolves on the next run (2026-12-15, sandbox).
- If the catalog has a product feed switched on, the next feed refresh overwrites uploaded products that share an ID. Use a catalog without an active feed.
- After the first import finishes, Text switches on the "Recommend products" skill, unless the organization has several AI agents or the agent already uses another catalog. "Any store via API" uses the first catalog created when there are several.
- Upload limit is 50 MB per file; the service refuses larger catalogs rather than chunking them.
- Results can be confirmed in the Text app or by asking the AI Agent about the product.
- Alternative not used: a product feed ("Import a product feed into a catalog") makes Text fetch a feed URL on a schedule. It needs a public URL serving the converted file and cannot delete products.

## Mapping

| BigCommerce | Text |
| --- | --- |
| product `id` | `id` = `bigcommerce-product-{id}` |
| `name` | `title` |
| `description`, HTML stripped, entities decoded | `description`; empty makes the product invalid |
| `/v2/store` `secure_url` + `custom_url.url` | `url` |
| `/v2/store` `currency` | `currency` |
| `categories` IDs resolved to names | `categories`; unresolved IDs are dropped, none left makes the product invalid |
| `images`, thumbnail first then `sort_order`; `url_standard`, `description` | `images[].url`, `alt_text`; none makes the product invalid |
| `sku` (when set), `type` | `attributes` `sku` and `type` |
| each variant `id`, `sku` | `variants[].id` = `bigcommerce-variant-{id}`, `sku` |
| variant `option_values` (`option_display_name` to `label`) | `variants[].options` |
| variant `calculated_price` | `variants[].price`; missing makes the product invalid |
| availability rule below | `variants[].available` |

`calculated_price` includes the sale price and price adjustment rules. It excludes customer-group, price-list and channel pricing, and tax adjustments. Product modifiers are not mapped. The store's default currency is used; there is no multi-currency support. 2026-12-09, sandbox: every product without options returned exactly one variant with empty `option_values`.

### Availability

A variant is `available: true` when all of these hold:

1. Product `availability` is `available` or `preorder`.
2. The variant is not `purchasing_disabled`.
3. Stock: `inventory_tracking` `none` counts as in stock; `product` needs product `inventory_level` above 0; `variant` needs the variant's `inventory_level` above 0.

Out-of-stock variants stay in Text with `available: false`, so the AI Agent can say a product is out of stock. Preorder counts as available.

### Eligibility

A product is synced when `is_visible` is true, `availability` is not `disabled`, and it passes validation. Anything else that this service uploaded earlier is deleted from Text. A product that fails validation is skipped with a warning (`product_id` and field) and counted as `invalid_count`; skipped products do not fail the run.

## Constraints that shape the design

- **Stock changes do not always change `date_modified`.** BigCommerce documents that stock changes made through the Inventory API may not update `date_modified`. 2026-12-09, BigCommerce sandbox: a control-panel stock edit (product-level tracking, 0 → 5) did not change `date_modified`; a price edit did. So incremental sync also compares each product's product-level `inventory_level` with the value state recorded on the last successful run; a missing or different value counts as changed. For variant-tracked products the product-level value is the total across variants, so stock moving between variants with an unchanged total is caught only by webhooks (inventory events) or the next full sync.
- **Webhook payloads carry IDs only.** Product events have `data.type` and `data.id`; inventory events add `data.inventory.product_id`. An event without a usable product ID requests a full sync. Not verified: the exact `store/sku/inventory/updated` payload was not recorded.
- **Webhook delivery.** The destination must be HTTPS on port 443 and answer 200 promptly (the service answers immediately and syncs asynchronously). BigCommerce retries failed deliveries for 48 hours, then deactivates the hook; rerunning `register-webhooks` reactivates it. BigCommerce recommends webhooks over polling `date_modified`.
- **No deleted-products listing.** The service finds deletions by diffing the store's current product IDs against the IDs in state.
- **Rate limits.** BigCommerce signals 429 with `X-Rate-Limit-Time-Reset-Ms`. Reads retry up to three attempts, waiting for the reset time (or `Retry-After`). Writes are not retried.
- **Listing integrity.** A listing page error, a changed total or a duplicate ID fails the run before anything is changed or deleted.

## Sync behaviour

1. List the store, then work out eligible products and, per mode, the changed set: full is all eligible products; incremental is products modified since the watermark minus 2 minutes, plus products whose listed `inventory_level` is missing from state or differs from it; a webhook run adds the product IDs from events.
2. Fetch changed products, map and validate them, upload if any, and wait for the import job.
3. Delete state IDs that are no longer eligible, subject to the safety guard: no deletion when eligible count is zero while state is not, or when deletions exceed `MAX_DELETE_FRACTION` (default 0.5) of state, unless `--allow-mass-delete`. This step runs even when the upload failed or its outcome is unknown; it is skipped only when reading the store fails, the guard refuses, or the run is cancelled.
4. Save state atomically and advance the watermark only if the upload (when there was one) finished `done` with `failed_count` 0 and deletions succeeded. On the same condition, record the listed `inventory_level` of every product fetched in this run (valid or invalid) and drop entries for products no longer listed; after a failed run the old levels stay, so the next run retries.

On the first run nothing is deleted (state is empty), and incremental behaves as full until a watermark exists. IDs are saved to state before the upload is sent, so an upload with an unknown outcome cannot leave undeletable products in Text. A refused deletion under `serve` is logged each run while uploads continue. One sync runs at a time; a lock file next to the state file stops `once` while `serve` is running.

## Staleness windows

Time between a change in BigCommerce and Text showing it. "Indexing" is Text's time to index an accepted import.

| Mode | Window | Default | Measured |
| --- | --- | --- | --- |
| Scheduled full | `FULL_SYNC_INTERVAL` + run time + indexing. Catches everything, including stock moving between variants with an unchanged product total, and deletions. | about 6 h | Run plus indexing: about 6 s for 12 products. |
| Incremental | `INCREMENTAL_SYNC_INTERVAL` + run time + indexing, for changes that bump `date_modified` or change the product-level `inventory_level`. Stock moving between variants with an unchanged product total waits for the next full sync or webhook. Deletions run every time the store is read completely, even when the upload fails. | about 15 min | Run plus indexing: about 2–3 s. |
| Webhook-triggered | `WEBHOOK_DEBOUNCE` (up to `WEBHOOK_MAX_DELAY` under continuous bursts) + run time + indexing. Missed or deactivated webhooks fall back to the incremental and full windows. | about 1 min | 77 s from saving the change in the control panel to the import finishing. |

Run time grows with catalog size: the listing reads 250 products per request and changed products are fetched 50 per request. The sandbox store had 18 products, 12 of them eligible.

## Verification

Filled from a live sandbox run: a BigCommerce sandbox store, a Text test organization, and a cloudflared tunnel for webhooks.

| Check | Result |
| --- | --- |
| Dry run output matches the storefront | Pass. 12 products written; 1 skipped as invalid (no description). Price and stock of two products checked against the storefront. |
| Full sync: `failed_count` and Text content | Pass. 12 indexed, `failed_count` 0; catalog `ready` with `product_count` 12. |
| Price change visible after full / incremental / webhook run | Pass in all three modes: the changed product was indexed, the others skipped as unchanged. |
| Stock change visible after full / incremental / webhook run | Pass in all three modes. Incremental catches it through the `inventory_level` comparison, because `date_modified` does not change. |
| Hidden product removed from Text | Pass, through the webhook sync. Hiding a product does change `date_modified`. `product_count` 12 → 11. |
| Deleted product removed from Text | Pass, through the webhook sync. `product_count` 12 → 11. |
| PAT scope that worked for DELETE | The documented `accounts--my:ro` scope was not checked separately from the PAT used. |
| Measured staleness | See the table above. |
| Upload into a catalog ID (2026-12-15) | Pass. Full sync through `POST /v1/catalogs/{catalog_id}/imports` with `TEXT_CATALOG_ID` empty: job `done`, 11 products skipped as unchanged, `failed_count` 0, into the organization's existing single catalog. Not run live: a changed product indexed through the new endpoint, and the several-catalogs and no-catalog paths, because Text has no endpoint to delete a catalog. |
| Webhook registration | `register-webhooks` returned HTTP 422 while a new cloudflared quick-tunnel hostname was still propagating, and succeeded a minute later. |

Automated tests use synthetic fixtures and loopback servers; see [testing](testing.md).
