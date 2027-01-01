BINARY  := doneness
# bin/ holds the committed helper scripts, so build output goes to build/.
OUT     := build
SCRIPTS := $(wildcard bin/*)
SCRIPT_DIR ?= $(HOME)/bin
SKILL_SUITES := skills/bead-loop/tests/bead-loop-tests skills/bead-prep/tests/bead-prep-tests
# What `make check` compares skills/ with, and SKILLS_SKIP=1 to leave the
# suites to another job. A plain environment variable overrides neither.
SKILLS_BASE := origin/main
SKILLS_SKIP :=

.DEFAULT_GOAL := help
.PHONY: $(SKILL_SUITES)
.PHONY: help build run test guard-test contract-test skills-test skills-check cover lint fmt tidy fix check install install-scripts clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Compile to ./build
	go build -o $(OUT)/$(BINARY) .

run: ## Run without building a binary (make run ARGS="-flat demo")
	go run . $(ARGS)

test: ## Run tests with the race detector
	go test -race ./...

guard-test: ## Test the ledger guard and signal intake on real ledgers (needs the ledger tools; slow)
	DONENESS_LEDGER_E2E=1 go test -count=1 -timeout 20m -run 'TestLedgerGuardEndToEnd|TestIntakeEndToEnd' -v .

contract-test: ## Check the output read from the installed gstack, bd, dolt and bops (about a minute)
	DONENESS_CONTRACT=1 go test -count=1 -timeout 15m -run '^TestContract$$' -v ./internal/contract

# Run by make, not as background jobs of one shell: those ignore INT, so Ctrl-C
# would leave them running.
skills-test: ## Test the bead-loop and bead-prep scripts, side by side (needs jq; takes minutes)
	@$(MAKE) --no-print-directory -k -j2 $(SKILL_SUITES)

# Each suite's output is held until it ends, so the two do not mix. Ctrl-C prints
# what there was. A signal that does not reach the suite waits for it to end.
$(SKILL_SUITES):
	@log=$$(mktemp) || exit 1; \
	trap 'printf "\n== %s\n" "$@"; cat "$$log"; rm -f "$$log"' EXIT; \
	trap 'exit 129' HUP; trap 'exit 130' INT; trap 'exit 143' TERM; \
	$@ >"$$log" 2>&1; exit $$?

cover: ## Run tests and open an HTML coverage report
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out

lint: ## Run golangci-lint (includes go vet and staticcheck)
	golangci-lint run

fmt: ## Format code and fix imports (rewrites files)
	golangci-lint fmt

tidy: ## Sync go.mod and go.sum with the imports in the code (rewrites files)
	go mod tidy

fix: fmt tidy ## Rewrite formatting and go.mod/go.sum; run when check complains

# check only verifies, so doneness's own done-gate (.doneness.json) can run it
# and trust that a green tree is the tree that was tested.
check: ## Everything that must pass before a commit (read-only)
	golangci-lint fmt --diff
	go mod tidy -diff
	golangci-lint run
	DONENESS_CONTRACT= go test -race ./...
	@$(MAKE) --no-print-directory skills-check

# The base is where the branch left SKILLS_BASE, so what lands there later does
# not count. Where git cannot answer, the suites run.
skills-check: ## Run the skill suites if the branch changes skills/ (part of check)
	@if [ '$(SKILLS_SKIP)' = 1 ]; then echo 'skill suites not run: SKILLS_SKIP is 1'; exit 0; fi; \
	if base=$$(git merge-base $(SKILLS_BASE) HEAD) && \
		changed=$$(git diff --name-only $$base -- skills && git ls-files --others --exclude-standard -- skills) && \
		[ -z "$$changed" ]; then \
		echo 'skill suites not run: skills/ is unchanged since $(SKILLS_BASE)'; \
	else $(MAKE) --no-print-directory skills-test; fi

install: ## Install doneness into $(go env GOBIN) or ~/go/bin
	go install .

install-scripts: ## Copy the helper scripts in bin/ to $(SCRIPT_DIR) (default ~/bin)
	mkdir -p $(SCRIPT_DIR)
	install -m 0755 $(SCRIPTS) $(SCRIPT_DIR)/

clean: ## Remove build and coverage output
	rm -rf $(OUT) coverage.out
