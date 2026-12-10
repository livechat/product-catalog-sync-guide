# Testing the sync service

## Go tests

```sh
go test -race ./...
go vet ./...
```

The tests use synthetic BigCommerce and Text servers over loopback HTTP (`internal/bigcommerce/bigcommercetest`, `internal/textapi/texttest`) and the fixtures in `testdata/`. They use synthetic credentials only. They cover:

- BigCommerce extraction: pagination, a changed product total mid-listing, `id:in` batching, category resolution, mapping against a golden file, availability rules, missing prices, store errors.
- The sync algorithm: full and incremental selection, a price change appearing on the next run, a stock change without a `date_modified` change appearing on the next incremental run, deletion of removed and invalid products, the mass-delete guard (absolute and by fraction, counted against state before the upload), the watermark held back when `failed_count` is above zero, dry run making no Text calls.
- State: atomic save and load, a corrupt file, and the lock that stops `once` while `serve` runs.
- Webhooks: secret check, product and inventory payloads, malformed bodies requesting a full sync, debounce, the max-delay ceiling, registration (create, update, other destinations, pagination), and `serve` running a sync after a webhook.
- Configuration defaults and validation.

## Docker smoke test

```sh
docker build -t catalog-sync .
docker run --rm catalog-sync --help
```

This checks image construction and the non-root entry point. CI runs `gofmt`, `go vet`, `go test -race ./...` and the image build. No real BigCommerce or Text call runs in CI.

## Against a real store

Use a BigCommerce sandbox store and a Text test organization (deleting products must be acceptable there). Follow the README: `once full --dry-run`, `once full`, then change a price or stock level and run `once incremental`, and finally `serve` with a cloudflared tunnel and `register-webhooks`. Text has no read-back endpoint for a single product, so check results in the Text app or by asking the AI Agent. Record what you observe in the Verification section of the [technical notes](technical-notes.md).
