GO ?= go
export GO
GOEXE := $(shell $(GO) env GOEXE)
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin

.PHONY: deps hooks build build-nightshift-worker build-broker build-arena-agent build-broker-image build-workspace-image run install check test race vet gate gate-quick smoke smoke-built smoke-durable-extension release release-publish benchmark harness-bench test-harness-bench test-arena-adapter test-terminal-bench-compare test-install test-self-update test-broker-container test-broker-cluster test-broker-codex-usage test-extensions

build:
	$(GO) build -mod=vendor -trimpath -ldflags="-s -w" -o bin/ompig-slim$(GOEXE) ./cmd/ompig-slim

# Arena task images are linux/amd64. Harbor builds host-architecture images for
# some other datasets, so ARENA_GOARCH can be overridden for those local runs.
ARENA_GOARCH ?= amd64
build-arena-agent:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARENA_GOARCH) $(GO) build -mod=vendor -trimpath -ldflags="-s -w" -o bin/ompig-slim-linux-$(ARENA_GOARCH) ./cmd/ompig-slim

# Unmodified dependencies are restored locally; the patched PiG tree stays tracked.
deps:
ifeq ($(OS),Windows_NT)
	powershell -NoProfile -ExecutionPolicy Bypass -File scripts/bootstrap-vendor.ps1
else
	bash scripts/bootstrap-vendor.sh
endif

# Point Git at tracked hooks in config/githooks/ (Husky-style pre-commit gate).
hooks:
ifeq ($(OS),Windows_NT)
	@git rev-parse --git-dir >NUL 2>&1 && git config core.hooksPath config/githooks || exit 0
else
	@if command -v git >/dev/null 2>&1 && git rev-parse --git-dir >/dev/null 2>&1 && [ "$$(git config --get core.hooksPath 2>/dev/null || true)" != "config/githooks" ]; then \
		git config core.hooksPath config/githooks; \
	fi
endif

build build-nightshift-worker build-arena-agent build-broker run install check test race vet: | deps hooks

build-nightshift-worker:
	$(GO) build -mod=vendor -trimpath -ldflags="-s -w" -o bin/ompig-nightshift-worker$(GOEXE) ./cmd/ompig-nightshift-worker

build-broker:
	$(GO) build -mod=vendor -trimpath -ldflags="-s -w" -o bin/ompig-slim-broker$(GOEXE) ./cmd/ompig-slim-broker

# The image is the deployable artifact for the storage service. Building it is
# separate from testing it so CI can test the exact image it publishes.
build-broker-image:
	docker build -f docker/Dockerfile.broker -t ompig-slim-broker .

# The workspace image is the lightweight agent environment published with releases.
build-workspace-image:
	docker build -f docker/Dockerfile.workspace -t ompig-slim-workspace .

run:
	$(GO) run -mod=vendor ./cmd/ompig-slim $(ARGS)

install:
	$(GO) build -mod=vendor -trimpath -ldflags="-s -w" -o "$(BINDIR)/ompig-slim$(GOEXE)" ./cmd/ompig-slim

check test race vet:
ifeq ($(OS),Windows_NT)
	powershell -NoProfile -ExecutionPolicy Bypass -File scripts/check-go.ps1 -Mode $@
else
	bash scripts/check-go.sh $@
endif

# The quality gate is the single entry point every change must pass: build,
# new-code lint, vet, slop rules, diff checks, debt ratchet, then tests. It
# does not replace `make check`, which still vets the vendored PiG tree; the
# gate owns the repo's own code and the AI-slop patterns. `--quick` runs only
# the cheap pre-commit checks.
gate: | deps hooks
ifeq ($(OS),Windows_NT)
	@echo "make gate is Linux/macOS only; run scripts/quality/gate.sh under Git Bash"
	@exit 1
else
	bash scripts/quality/gate.sh $(GATE_ARGS)
endif

gate-quick: | deps hooks
ifeq ($(OS),Windows_NT)
	@echo "make gate-quick is Linux/macOS only"
	@exit 1
else
	bash scripts/quality/gate.sh --quick
endif

smoke: build
	$(MAKE) smoke-built
ifneq ($(OS),Windows_NT)
	$(MAKE) smoke-durable-extension
endif

smoke-durable-extension: build build-nightshift-worker
	python3 scripts/smoke-test-durable.py ./bin/ompig-slim --worker ./bin/ompig-nightshift-worker

# CI extracts a verified release binary before calling this build-free target.
smoke-built:
ifeq ($(OS),Windows_NT)
	python scripts/smoke-test-windows.py ./bin/ompig-slim.exe
else
	python3 scripts/smoke-test-account-routing.py ./bin/ompig-slim
	python3 scripts/smoke-test-provider-recovery.py ./bin/ompig-slim
	python3 scripts/smoke-test-codex-account-policy.py ./bin/ompig-slim
	python3 scripts/smoke-test-model-discovery.py ./bin/ompig-slim
	python3 scripts/smoke-test-t3-compat.py ./bin/ompig-slim
	python3 scripts/smoke-test-acp.py ./bin/ompig-slim
	python3 scripts/measure-startup.py ./bin/ompig-slim --isolated --model @default --runs 1
	python3 scripts/measure-resume.py ./bin/ompig-slim --turns 40 --runs 1
	python3 scripts/measure-resume.py ./bin/ompig-slim --turns 40 --via-picker --runs 1
	python3 scripts/smoke-test-compaction-fallback.py ./bin/ompig-slim
	python3 scripts/smoke-test-resume-scrollback.py ./bin/ompig-slim
	python3 scripts/smoke-test-image-mentions.py ./bin/ompig-slim
	python3 scripts/smoke-test-idle-compaction.py ./bin/ompig-slim
	python3 scripts/smoke-test-compaction-info.py ./bin/ompig-slim
	python3 scripts/smoke-test-model-context.py ./bin/ompig-slim
	python3 scripts/smoke-test-model-author.py ./bin/ompig-slim
	python3 scripts/smoke-test-durable.py ./bin/ompig-slim
	python3 scripts/test-model-menu.py
	python3 scripts/smoke-test-model-menu.py ./bin/ompig-slim
	python3 scripts/smoke-test-custom-agent-role.py ./bin/ompig-slim
	python3 scripts/measure-model-switch.py ./bin/ompig-slim --runs 1 --rtt-ms 20 --check-ui
	python3 scripts/smoke-test-logout.py ./bin/ompig-slim
	python3 scripts/smoke-test-quit.py ./bin/ompig-slim
	python3 scripts/smoke-test-slash-suggestions.py ./bin/ompig-slim
	python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim
	python3 scripts/smoke-test-session-stats.py ./bin/ompig-slim
	python3 scripts/smoke-test-info-widgets.py ./bin/ompig-slim
	python3 scripts/smoke-test-mistral-usage.py ./bin/ompig-slim
	python3 scripts/smoke-test-mistral-content.py ./bin/ompig-slim
	python3 scripts/smoke-test-todo-arguments.py ./bin/ompig-slim
	python3 scripts/smoke-test-streaming-rules.py ./bin/ompig-slim
	python3 scripts/smoke-test-streaming-rules.py ./bin/ompig-slim --tui
	python3 scripts/measure-model-menu.py ./bin/ompig-slim --legacy-settings --runs 1
	python3 scripts/measure-model-menu.py ./bin/ompig-slim --stale-cycle --runs 1
	python3 scripts/smoke-test-opencode-free.py ./bin/ompig-slim
	python3 scripts/smoke-test-codemode-binary.py ./bin/ompig-slim
	python3 scripts/smoke-test-background-tasks.py ./bin/ompig-slim
	python3 scripts/smoke-test-gemini-decisions.py ./bin/ompig-slim
	python3 scripts/smoke-test-subagents-binary.py ./bin/ompig-slim
	python3 scripts/smoke-test-subagent-ui.py ./bin/ompig-slim
	python3 scripts/smoke-test-subagent-results.py ./bin/ompig-slim
	python3 scripts/smoke-test-web-tools-binary.py ./bin/ompig-slim
	python3 scripts/smoke-test-harness-bench.py ./bin/ompig-slim
	python3 scripts/smoke-test-agent-state.py ./bin/ompig-slim
	python3 scripts/smoke-test-goal-interruption.py ./bin/ompig-slim
	python3 scripts/smoke-test-goal-interruption.py ./bin/ompig-slim --quota
	python3 scripts/smoke-test-goal-blockers.py ./bin/ompig-slim
	python3 scripts/smoke-test-goal-ui.py ./bin/ompig-slim
endif

release:
	bash scripts/build-binaries.sh $(ARGS)

# Prepare a versioned commit and publish it only when VERSION is explicit.
release-publish:
	bash scripts/release.sh $(VERSION) --publish

# Exercise the user-facing installer against a loopback release server; needs
# only Python 3, bash, and the usual archive/HTTP tools. The Windows suite also
# drives the installed executable, so it builds one first.
ifeq ($(OS),Windows_NT)
test-install: build
endif
test-install:
ifeq ($(OS),Windows_NT)
	python scripts/test-install-windows.py ./bin/ompig-slim.exe
else
	python3 scripts/test-install.py
endif

# Run the installable extensions' own test suites. They live in a separate Go
# module per extension because PiG builds each one against the SDK staged for the
# running version, which a test needs a `replace` for; the script adds and
# removes it. The adapters themselves ship as extensions, not in the binary.
test-extensions: build
	bash scripts/test-extensions.sh

# Prove `ompig-slim update` and `upgrade` on the real executable: they replace
# the file the installer placed, and refuse an installation it did not create.
# Builds no Go code and reaches no network beyond loopback.
test-self-update: build
ifeq ($(OS),Windows_NT)
	python scripts/test-install-windows.py ./bin/ompig-slim.exe
else
	python3 scripts/test-self-update.py ./bin/ompig-slim
endif

# Drive the deployable container: authorization, revisions, the credential lease,
# restart durability and two real clients. Needs a Docker daemon; builds the
# image and the client executable first, and touches no user profile.
test-broker-container: build
	python3 scripts/test-broker-container.py --binary ./bin/ompig-slim

# The deployed shape: one broker host and two client containers on a private
# network. Needs a Docker daemon; builds the broker image and a client image from
# this checkout, then drives synchronization, credentials and connection setup.
test-broker-cluster: build
	python3 scripts/test-broker-cluster.py --binary ./bin/ompig-slim

test-broker-codex-usage: build build-broker
	python3 scripts/smoke-test-broker-codex-usage.py ./bin/ompig-slim ./bin/ompig-slim-broker

# Install the pinned baselines first; benchmark never rebuilds the measured CLI.
benchmark:
	python3 scripts/benchmark.py --slim ./bin/ompig-slim $(ARGS)

# Run the outcome-based harness suite. Pass MODEL and optionally BINARY,
# CLI_FLAVOR, PROVIDER, TRIALS, TRIAL_NUMBERS, WORKERS, DIFFICULTY, or extra
# harness_bench.py flags in ARGS.
harness-bench:
	@test -n "$(MODEL)" || { echo "MODEL is required, for example: make harness-bench MODEL=provider/model-id" >&2; exit 2; }
	python3 scripts/harness_bench.py --binary "$(or $(BINARY),./bin/ompig-slim)" --model "$(MODEL)" $(if $(CLI_FLAVOR),--cli-flavor "$(CLI_FLAVOR)") $(if $(PROVIDER),--provider "$(PROVIDER)") $(if $(TRIALS),--trials "$(TRIALS)") $(if $(TRIAL_NUMBERS),--trial-numbers "$(TRIAL_NUMBERS)") $(if $(WORKERS),--workers "$(WORKERS)") $(if $(DIFFICULTY),--difficulty "$(DIFFICULTY)") $(ARGS)

test-harness-bench:
	python3 scripts/test_harness_bench.py
	python3 scripts/harness_bench.py --validate

test-arena-adapter:
	python3 scripts/test_arena_adapter.py

test-terminal-bench-compare:
	python3 scripts/test_terminal_bench_compare.py
