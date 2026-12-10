# BigCommerce catalog sync

Language for the developer example that keeps Text's Product Directory in sync with a BigCommerce store.

## Language

**Developer example**:
A working reference integration that developers learn from, adapt, and operate for their own stores within a documented compatibility scope.
_Avoid_: Managed connector, supported integration

**Full sync**:
A run that reads every eligible product from the store, uploads all of them to Text's Product Directory, and deletes products that are no longer eligible. It runs at startup and every `FULL_SYNC_INTERVAL`.
_Avoid_: Initial upload, reload

**Incremental sync**:
A run that uploads only products whose `date_modified` is at or after the last successful sync (minus a small clock-skew margin) or whose product-level `inventory_level` differs from the last successful run, and still deletes products that are no longer eligible. It runs every `INCREMENTAL_SYNC_INTERVAL`.
_Avoid_: Delta, partial sync

**Webhook-triggered sync**:
An incremental sync started by BigCommerce webhooks, after a quiet period (`WEBHOOK_DEBOUNCE`) and fetching the products named in the events.
_Avoid_: Real-time sync, push sync

**Staleness window**:
The longest time Text can show out-of-date product data after a change in the store, for a given sync mode: the run interval (or debounce), plus run time, plus Text's indexing time.
_Avoid_: Latency, delay (when referring to the guaranteed bound)

**Discontinued product**:
A product that is no longer eligible for Text: hidden, disabled, deleted in the store, or failing validation. A sync deletes it from Text if it uploaded it earlier.
_Avoid_: Removed product, inactive product

**Product**:
A catalog item, such as a shirt, that groups its purchasable variants.
_Avoid_: Variant, SKU when referring to the whole product

**Variant**:
A particular purchasable form of a product, such as a blue shirt in size M, with its own identity, price, and availability. A product without choices has a single variant.
_Avoid_: Separate product when referring to a size/color choice
