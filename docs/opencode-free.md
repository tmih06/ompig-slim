# Use OpenCode's free models

Run a chat model directly from ompig-slim:

```sh
ompig-slim --model opencode-free/deepseek-v4.1-flash-free
```

No login, extension, OpenCode installation, Bun, additional binary, or local
server is required. ompig-slim executes its own tools and uses the transport
each model publishes. `--offline` disables startup discovery, not explicitly
requested inference.

## Find models in the hub

1. Run `/model`.
2. Press Right to focus the model browser.
3. Search for `opencode-free`.

The online catalog is the tool-calling, explicitly zero-cost chat roster at
[OpenCode's models endpoint](https://opencode.ai/inference/openai/v1/models).
A successful refresh replaces removed or renamed rows; the bundled snapshot is
only the offline or pre-fetch fallback. Jev remains available as a judge model.
Filter by **judge** to find **Jev 1.13 Free**. Jev cannot be selected as the
chat model.

When building from source, run `make install` to update the installed command.
`make build` updates only `bin/ompig-slim`. Restart existing sessions after
installation.

## Bundled free-model snapshot

All IDs below use the `opencode-free/` provider prefix. Catalog prices are zero.
This table is the bundled offline snapshot at the time of this documentation
update; the live endpoint remains authoritative.

| Model ID | API | Context tokens | Maximum output tokens |
| --- | --- | ---: | ---: |
| `big-pickle` | chat completions | 200000 | 32000 |
| `mimo-v2.6-flash-free` | chat completions | 200000 | 32000 |
| `deepseek-v4.1-flash-free` | chat completions | 200000 | 32000 |
| `iceman-free` | chat completions | 262144 | 131072 |
| `nemotron-3.5-super-vl-free` | chat completions | 1048576 | 131072 |
| `nemotron-3.5-lightning-free` | chat completions | 262144 | 262144 |
| `hy4-flash-free` | chat completions | 1048576 | 65536 |
| `seaglass-alpha-free` | chat completions | 1048576 | 131072 |
| `subq-savant-1.4-free` | OpenAI Responses | 4194304 | 4194304 |
| `muse-ember-1.1-free` | OpenAI Responses | 1048576 | 270000 |
| `flint-v1.1-free` | chat completions | 262144 | 262144 |
| `jev-1.13-free` | judge | 32000 | Not applicable |

Chat models expose text and image inputs where the native runtime and upstream
both support them. Audio, video, and PDF input formats are not exposed by the
chat runtime. Reasoning effort is sent only for models that advertise it, and
only with a value that model publishes: OpenCode's per-model effort list
decides which levels the `/model` manager and `--thinking` accept. A model
that reasons without an effort control sends no effort. The runtime applies
its normal output budgets, including an explicit caller budget when supplied.

## Use Jev as a judge

Jev is a native classifier, not chat completions. Assign
`opencode-free/jev-1.13-free` to the `judge` role in `/model`; codemode then
selects it automatically without a script-level model or role choice:

```js
const result = await models.judge({
	state: { answer: 4 },
	questions: {
		correct: {
			type: "bool",
			instructions: "Is the answer to 2 + 2 correct?",
			criteria: { true: "Correct", false: "Incorrect" },
		},
	},
});
if (result.stopReason !== "stop") throw new Error(result.errorMessage);
text(result.answers.correct.value);
```

The native judge result includes classifier metadata when Jev provides it.
Jev sends this request to `https://opencode.ai/inference/systemone/v1/systemone`
with the public free-tier credential. It returns typed answers through the judge
model pipeline.

## Compatibility limits

Chat requests go directly to the endpoint and wire API each model publishes,
currently `https://opencode.ai/inference/openai/v1/chat/completions` or
`https://opencode.ai/inference/openai/v1/responses`. Both APIs use fresh
session-affinity identifiers, OpenCode-compatible headers, and a shared native
Go uTLS client matching Bun 1.4.4's TLS profile. Certificate verification
remains enabled. The provider does not read saved OpenCode credentials or
sessions.

Chat requests prepend the complete embedded OpenCode system preamble, with the
selected model's identity. The preamble costs roughly 3,000 context tokens and
describes tools that ompig-slim does not implement. An appended instruction
restricts calls to the real tools supplied with the request. Caller tools,
results, and instructions remain intact. The gateway may reject requests
without tools. Jev requests do not use the chat preamble.

Requests have a five-minute timeout and cancel with the caller's context. The
client does not follow redirects. Quota and inference errors use the standard
runtime error and retry policy. When the gateway rejects a request with a
`FreeUsageLimitError` or `GoUsageLimitError` 429, the error also shows the time
left until the allowance resets. That countdown comes from the gateway's
`Retry-After` header, the same value the OpenCode client uses. A response
without a usable `Retry-After` shows the plain quota error. OpenCode controls
availability, quotas, routing, and billing. This experimental compatibility
client is not an official OpenCode client. Gateway changes can break it. Review
the service's terms before use.

## Verify the implementation

```sh
make check
make smoke
python3 scripts/smoke-test-opencode-free.py ./bin/ompig-slim --live
```

The smoke test uses an isolated profile and an empty executable search path.
It checks CLI discovery and searches for every bundled model in the real
`/model` hub. With `--live`, it asks each chat model to read a random temporary
file through ompig-slim's `read` tool.

The Go regression suite checks chat-completions and OpenAI Responses routes and
Jev's native judge route against HTTP fixtures. It checks model metadata,
keyless availability, selected identities, caller tools, fresh affinity
headers, request budgets, reasoning compatibility, and quota errors.

The implementation is in `vendor/github.com/MichaelKinsy/PiG/ai/opencode_free*.go`
and `vendor/github.com/MichaelKinsy/PiG/ai/opencode_models.go`. The preamble
and identifier encoding derive from OpenCode at
`b75b1583962ddc9ad2a057d3a3641b770321aa9e`. The preamble comes from a synthetic
session, with temporary working paths replaced by `.`. The MIT notice is in
`vendor/github.com/MichaelKinsy/PiG/ai/opencode_free_data/LICENSE`.
