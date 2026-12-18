# BigCommerce product catalog sync for Text

Keeps your Text product catalog matching a BigCommerce store. A Go service sends new and changed products to the Text Product Directory, and removes the products that are deleted, hidden, disabled, or invalid in the store. It syncs on two schedules and when BigCommerce sends a webhook.

See the [full setup guide](https://www.text.com/docs/guides/sync-bigcommerce-catalog).

## Quickstart

Requires Docker with Docker Compose, a BigCommerce store-level API account with the read-only **Products** and **Information & settings** scopes, and a Text personal access token with the `accounts--my:ro` scope. Follow the setup guide above to create both credentials.

```shell
git clone https://github.com/livechat/product-catalog-sync-guide.git
cd product-catalog-sync-guide
cp .env.example .env    # set BIGCOMMERCE_STORE_HASH, BIGCOMMERCE_ACCESS_TOKEN, and TEXT_BASIC_AUTH
docker compose build
```

Preview the products with a dry run, which sends nothing to Text. Then run the first full sync:

```shell
docker compose run --rm catalog-sync once full --dry-run
docker compose run --rm --entrypoint cat catalog-sync /app/output/products.json
docker compose run --rm catalog-sync once full
```

Each run logs a JSON summary. `once` exits with `1` on any error. To run one incremental sync, use `once incremental`. `once` refuses to run while the service is running, so stop it first with `docker compose stop catalog-sync`.

Then start the service, which runs a full sync at startup and then on the schedule you set:

```shell
docker compose up -d
docker compose logs -f catalog-sync
```

To add webhooks, set `WEBHOOK_SECRET` and `WEBHOOK_PUBLIC_URL` in `.env`, restart the service with `docker compose up -d --force-recreate`, and register the webhooks in BigCommerce:

```shell
docker compose run --rm catalog-sync register-webhooks
```

Stop the service with `docker compose down`. The `catalog-state` volume keeps the list of products the service uploaded, and `docker compose down --volumes` deletes it.

**The service deletes from Text only the products it uploaded.** If a sync would delete all of those products, or more than `MAX_DELETE_FRACTION` of them, it logs `refusing mass deletion` and deletes nothing. To confirm genuine removals, stop the service and run `docker compose run --rm catalog-sync once full --allow-mass-delete`.

## Configuration

Empty values fall back to the defaults. The other settings, such as the webhook debounce, API timeouts, and the state file path, are in `.env.example` with their defaults.

| Variable                     | Required                           | Default                                  | Description                                                                                                                                                      |
| ---------------------------- | ---------------------------------- | ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `BIGCOMMERCE_STORE_HASH`     | Yes                                | —                                        | Store hash, lowercase letters and digits. It's the part after `/stores/` in the API path.                                                                        |
| `BIGCOMMERCE_ACCESS_TOKEN`   | Yes                                | —                                        | API account access token.                                                                                                                                        |
| `TEXT_BASIC_AUTH`            | Yes, except for dry runs           | —                                        | `Base64(account_id:personal_access_token)`, as Text displays it.                                                                                                 |
| `TEXT_CATALOG_ID`            | If you have more than one catalog  | —                                        | The catalog to sync, from `GET /v1/catalogs`. Empty uses the only catalog, or creates one on the first upload if there is none.                                  |
| `FULL_SYNC_INTERVAL`         | No                                 | `6h`                                     | How often the service runs a full sync.                                                                                                                          |
| `INCREMENTAL_SYNC_INTERVAL`  | No                                 | `15m`                                    | How often the service runs an incremental sync. `0` turns it off.                                                                                                |
| `WEBHOOK_SECRET`             | For webhooks                       | —                                        | Secret that BigCommerce sends in `X-Webhook-Secret`. Empty turns the webhook endpoint off.                                                                       |
| `WEBHOOK_PUBLIC_URL`         | For `register-webhooks`            | —                                        | Public HTTPS base URL of the service. `register-webhooks` appends `/webhooks/bigcommerce`.                                                                       |
| `LISTEN_ADDR`                | No                                 | `:8080`                                  | Address of the HTTP server. Compose publishes `127.0.0.1:8080:8080`, so changing the port also needs a change to the `ports` mapping in `docker-compose.yml`.     |
| `MAX_DELETE_FRACTION`        | No                                 | `0.5`                                    | A sync refuses to delete more than this fraction of the products it uploaded.                                                                                    |

Keep `.env` private because it holds both credentials. Git and the Docker build ignore it.

## Development

Requires Go 1.27. There are no third-party Go dependencies. The tests use synthetic BigCommerce and Text servers on loopback, so they need no credentials.

```shell
go test -race ./...
go vet ./...
```

Running the binary directly with `go run` reads the environment and doesn't load `.env`. Export your configuration first, and set `STATE_FILE` to a writable path:

```shell
export STATE_FILE=./state/state.json
go run ./cmd/catalog-sync once full --dry-run --output output/products.json
```

CI also runs `gofmt` and builds the Docker image.

## License

Licensed under the [MIT License](LICENSE).

---

See the full [Text documentation reference](https://www.text.com/docs).
