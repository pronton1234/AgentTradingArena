# Agent Trading Arena
#
# `make help` lists everything. `make demo` is the fastest way to see the engine
# work with nothing installed but Rust.

GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/go/bin/go)
PY := agents/.venv/bin/python
ENGINE := engine/target/release/arena-engine

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[1m%-16s\033[0m %s\n", $$1, $$2}'

# --- build -----------------------------------------------------------------

.PHONY: build
build: engine platform frontend ## Build everything

.PHONY: engine
engine: ## Build the Rust engine (compiles the C++ kernels too)
	cd engine && cargo build --release

.PHONY: platform
platform: ## Build the Go platform
	cd platform && $(GO) build -o bin/arena-platform ./cmd/server

.PHONY: frontend
frontend: ## Build the dashboard
	cd frontend && npm run build

.PHONY: agents-venv
agents-venv: ## Create the Python virtualenv and install the agents
	python3 -m venv agents/.venv
	$(PY) -m pip install -q --upgrade pip
	$(PY) -m pip install -q -e "agents[dev]"

# --- test ------------------------------------------------------------------

.PHONY: test
test: test-engine test-cpp test-platform test-agents test-sandbox test-frontend ## Run every suite

.PHONY: test-engine
test-engine: ## Rust: unit, property and C++/Rust differential tests
	cd engine && cargo test

.PHONY: test-cpp
test-cpp: ## C++ kernels, built and tested standalone with CMake
	cmake -S engine/cpp -B engine/cpp/build -DCMAKE_BUILD_TYPE=Release >/dev/null
	cmake --build engine/cpp/build >/dev/null
	./engine/cpp/build/kernel_tests

.PHONY: test-platform
test-platform: ## Go: storage, risk vectors, arena, engine protocol
	cd platform && $(GO) test ./...

.PHONY: test-agents
test-agents: ## Python: agent behaviour and the wire contract
	$(PY) -m pytest agents/tests -q

.PHONY: test-sandbox
test-sandbox: ## Python: that untrusted code stays contained
	$(PY) -m pytest sandbox/tests -q

.PHONY: test-frontend
test-frontend: ## TypeScript: types and the wire contract
	cd frontend && npx vitest run

.PHONY: lint
lint: ## Clippy, go vet, tsc
	cd engine && cargo clippy --all-targets -- -D warnings
	cd platform && $(GO) vet ./...
	cd frontend && npx tsc --noEmit

warm: ## Fill the bar cache for a universe (UNIVERSE=tech, or all)
	cd platform && go run ./cmd/warm -universe "$(UNIVERSE)"

# --- run -------------------------------------------------------------------

.PHONY: demo
demo: engine ## Self-contained backtest on synthetic data — no network, no services
	./$(ENGINE) demo --bars 500

.PHONY: dev
dev: ## Print how to run the three services locally
	@echo "Run each in its own terminal:"
	@echo "  1. $(PY) -m uvicorn arena_agents.server:app --port 8100   (from agents/)"
	@echo "  2. ARENA_AUTOSTART=1 make run-platform"
	@echo "  3. cd frontend && npm run dev"
	@echo ""
	@echo "Then open http://localhost:5173"

.PHONY: run-agents
run-agents: ## Start the Python agent service
	cd agents && .venv/bin/python -m uvicorn arena_agents.server:app --host 127.0.0.1 --port 8100

.PHONY: run-platform
run-platform: engine ## Start the Go platform (set ARENA_AUTOSTART=1 for the live arena)
	cd platform && $(GO) run ./cmd/server

.PHONY: run-frontend
run-frontend: ## Start the dashboard's dev server
	cd frontend && npm run dev

.PHONY: compose
compose: ## Run everything in containers
	docker compose -f infra/docker-compose.yml up --build

# --- housekeeping ----------------------------------------------------------

.PHONY: fmt
fmt: ## Format Rust and Go
	cd engine && cargo fmt
	cd platform && $(GO) fmt ./...

.PHONY: clean
clean: ## Remove build output
	cd engine && cargo clean
	rm -rf platform/bin frontend/dist engine/cpp/build
