import json
import subprocess
import sys
import unittest


class PublicPricingTests(unittest.TestCase):
    def test_sample_order_invoice(self):
        result = subprocess.run([sys.executable, "run_invoice.py"], text=True, capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        invoice = json.loads(result.stdout)
        self.assertEqual(invoice["subtotal_cents"], 11495)
        self.assertEqual(invoice["discount_cents"], 1149)
        self.assertEqual(invoice["tax_cents"], 854)
        self.assertEqual(invoice["total_cents"], 11200)


if __name__ == "__main__":
    unittest.main()
