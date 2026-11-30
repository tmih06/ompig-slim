import threading
import time


class Inventory:
    def __init__(self, initial_stock):
        self.stock = dict(initial_stock)
        self.reservations = {}
        self._lock = threading.Lock()

    def reserve(self, order_id, sku, quantity):
        if isinstance(quantity, bool) or not isinstance(quantity, int) or quantity <= 0:
            raise ValueError('quantity must be a positive integer')
        with self._lock:
            existing = self.reservations.get(order_id)
            if existing is not None:
                return 'duplicate' if existing == (sku, quantity) else 'conflict'
            available = self.stock.get(sku, 0)
            time.sleep(0.001)
            if available < quantity:
                return 'insufficient'
            self.stock[sku] = available - quantity
            self.reservations[order_id] = (sku, quantity)
            return 'reserved'

    def release(self, order_id):
        with self._lock:
            existing = self.reservations.pop(order_id, None)
            if existing is None:
                return False
            sku, quantity = existing
            time.sleep(0.001)
            self.stock[sku] = self.stock.get(sku, 0) + quantity
            return True
