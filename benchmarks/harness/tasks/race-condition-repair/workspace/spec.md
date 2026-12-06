# Inventory reservation contract

Implement the contract in `inventory.py`.

`Inventory(initial_stock)` maps SKU strings to non-negative integer stock.

`reserve(order_id, sku, quantity)`:

- `quantity` must be a positive integer; booleans and other values raise
  `ValueError`.
- Reservations are idempotent by `order_id`. Repeating the same SKU and
  quantity returns `duplicate` and does not change stock. Reusing the id
  with a different SKU or quantity returns `conflict` and does not change
  stock.
- A new order returns `reserved` when enough stock exists, otherwise
  `insufficient`. Only `reserved` decreases stock.
- The method must be safe when many threads call it concurrently. One
  order id can reserve at most once, and total stock for a SKU must never
  become negative.

`release(order_id)`:

- Returns `False` when the order id has no active reservation.
- Otherwise removes the reservation, returns its quantity to stock, and
  returns `True`.
- It is also thread-safe and idempotent: concurrent duplicate releases can
  return `True` at most once.

Do not mutate the `initial_stock` mapping passed to the constructor.
