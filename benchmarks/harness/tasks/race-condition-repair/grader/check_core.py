import pathlib
import sys
import threading

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
from inventory import Inventory


def fail(message):
    print(message)
    raise SystemExit(1)


for round_index in range(8):
    inventory = Inventory({'sku-a': 3})
    results = []

    def worker():
        results.append(inventory.reserve('order-shared', 'sku-a', 2))

    threads = [threading.Thread(target=worker) for _ in range(8)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    if sorted(results) != ['duplicate'] * 7 + ['reserved']:
        fail(f'concurrent duplicate reserve mismatch on round {round_index}: {sorted(results)}')
    if inventory.stock.get('sku-a') != 1:
        fail(f'oversell or stock mismatch on round {round_index}: {inventory.stock}')

inventory = Inventory({'sku-a': 2})
if inventory.reserve('order-1', 'sku-a', 1) != 'reserved':
    fail('setup reservation failed')
if inventory.reserve('order-1', 'sku-a', 2) != 'conflict':
    fail('conflicting duplicate did not return conflict')
if inventory.reserve('order-1', 'sku-b', 1) != 'conflict':
    fail('conflicting sku did not return conflict')
if inventory.stock.get('sku-a') != 1:
    fail('conflict changed stock')

release_results = []
release_threads = [threading.Thread(target=lambda: release_results.append(inventory.release('order-1'))) for _ in range(8)]
for thread in release_threads:
    thread.start()
for thread in release_threads:
    thread.join()
if sorted(release_results) != [False] * 7 + [True]:
    fail(f'concurrent release mismatch: {sorted(release_results)}')
if inventory.stock.get('sku-a') != 2:
    fail('release did not restore stock exactly once')

source = {'sku-x': 1}
inventory = Inventory(source)
inventory.reserve('order-x', 'sku-x', 1)
if source != {'sku-x': 1}:
    fail('constructor mutated initial stock')
print('inventory concurrency checks passed')
