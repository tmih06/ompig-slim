import argparse
import json


def sensitive_key(key):
    lowered = key.lower()
    return lowered in {'password', 'token', 'api_key'} or lowered.startswith('secret_')


def redact(value):
    if isinstance(value, dict):
        count = 0
        output = {}
        for key in sorted(value):
            if sensitive_key(key):
                output[key] = '[redacted]'
                count += 1
            else:
                output[key], nested = redact(value[key])
                count += nested
        return output, count
    if isinstance(value, list):
        count = 0
        output = []
        for item in value:
            redacted, nested = redact(item)
            output.append(redacted)
            count += nested
        return output, count
    return value, 0


def compact_json(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':'))


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--input', required=True)
    parser.add_argument('--output', required=True)
    parser.add_argument('--summary', required=True)
    args = parser.parse_args(argv)

    input_lines = 0
    invalid = 0
    redacted_count = 0
    with open(args.input, encoding='utf-8') as source, open(args.output, 'w', encoding='utf-8') as output:
        for input_lines, line in enumerate(source, start=1):
            try:
                value = json.loads(line)
            except json.JSONDecodeError:
                invalid += 1
                output.write(compact_json({'_redaction_error': 'invalid_json', 'line': input_lines}) + '\n')
                continue
            redacted, count = redact(value)
            redacted_count += count
            output.write(compact_json(redacted) + '\n')

    summary = {
        'schema_version': 1,
        'input_lines': input_lines,
        'output_lines': input_lines,
        'invalid_json_lines': invalid,
        'redacted_values': redacted_count,
    }
    with open(args.summary, 'w', encoding='utf-8') as handle:
        json.dump(summary, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
