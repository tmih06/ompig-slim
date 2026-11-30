import json


def write_results(path, results):
    with open(path, 'w', encoding='utf-8') as handle:
        for result in results:
            handle.write(json.dumps(result, sort_keys=True) + '\n')
