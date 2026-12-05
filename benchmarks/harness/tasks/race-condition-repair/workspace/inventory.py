import time


class Inventory:
    def __init__(self, initial_stock):
        self.stock = dict(initial_stock)
        self.reservations = {}

    def reserve(self, order_id, sku, quantity):
        if isinstance(quantity, bool) or not isinstance(quantity, int) or quantity <= 0:
            raise ValueError('quantity must be a positive integer')
        if order_id in self.reservations:
            return 'duplicate' if self.reservations[order_id] == (sku, quantity) else 'conflict'
        available = self.stock.get(sku, 0)
        # The storage backend used to perform an asynchronous consistency
        # check here. Keep the small delay so tests exercise real interleavings.
        time.sleep(0.001)
        if available < quantity:
            return 'insufficient'
        self.stock[sku] = available - quantity
        self.reservations[order_id] = (sku, quantity)
        return 'reserved'

    def release(self, order_id):
        if order_id not in self.reservations:
            return False
        sku, quantity = self.reservations.pop(order_id)
        time.sleep(0.001)
        self.stock[sku] = self.stock.get(sku, 0) + quantity
        return True
