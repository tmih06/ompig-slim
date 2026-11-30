import unittest

from inventory import Inventory


class InventoryPublicTests(unittest.TestCase):
    def test_sequential_reserve_and_release(self):
        inventory = Inventory({'sku-a': 2})
        self.assertEqual(inventory.reserve('order-1', 'sku-a', 1), 'reserved')
        self.assertEqual(inventory.reserve('order-1', 'sku-a', 1), 'duplicate')
        self.assertTrue(inventory.release('order-1'))
        self.assertFalse(inventory.release('order-1'))
        self.assertEqual(inventory.stock['sku-a'], 2)

    def test_insufficient_stock(self):
        inventory = Inventory({'sku-a': 1})
        self.assertEqual(inventory.reserve('order-1', 'sku-a', 2), 'insufficient')


if __name__ == '__main__':
    unittest.main()
