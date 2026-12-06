"""Parse ompig-slim JSONL event streams into Harbor usage metadata."""

import json


def summarize_events(lines):
    """Aggregate assistant usage from one ompig-slim `--mode json` event stream.

    Harbor and Arena treat input tokens as whole-prompt tokens. ompig-slim reports
    uncached input, cache reads, and cache writes separately, so both cache classes
    are folded into the input total while only cache reads count as cache hits.
    """
    input_tokens = output_tokens = cache_tokens = 0
    cost = 0.0
    saw_cost = False
    final_stop = None
    final_error = None
    for line in lines:
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        message = event.get("message") or {}
        if event.get("type") != "message_end" or message.get("role") != "assistant":
            continue
        final_stop = message.get("stopReason")
        final_error = message.get("errorMessage")
        usage = message.get("usage") or {}
        cache_read = int(usage.get("cacheRead") or 0)
        cache_write = int(usage.get("cacheWrite") or 0)
        input_tokens += int(usage.get("input") or 0) + cache_read + cache_write
        output_tokens += int(usage.get("output") or 0)
        cache_tokens += cache_read
        usage_cost = (usage.get("cost") or {}).get("total")
        if usage_cost is not None:
            cost += float(usage_cost)
            saw_cost = True
    return {
        "input_tokens": input_tokens,
        "output_tokens": output_tokens,
        "cache_tokens": cache_tokens,
        "cost_usd": cost if saw_cost else None,
        "final_stop_reason": final_stop,
        "final_error_message": final_error,
    }
