# passbroker Makefile
#
# The single source of truth for build, lint and test command strings. Humans,
# agents and CI run the same verbs, so a green `make ci` locally means the same
# checks CI runs. See Makefile.md for the reference.
#
#   - Bare `make` prints the grouped target list: a `## comment` after a target
#     shows up in `make help`, and a `##@ Section` line renders as a header.
#   - Recipes are tab-indented and run under bash, the same on macOS and Linux.

SHELL := bash

.DEFAULT_GOAL := help

.PHONY: help init doctor build lint format test vuln ci pre-commit clean \
        generate generate-check openapi-lint openapi-compat openapi-breaking \
        fake-run gh-runs-list gh-runs-watch gh-runs-status bump \
        publish-formula publish-scoop release

BIN_DIR := bin
DIST_DIR := dist

# Build version: `<RELEASE>+<SHA> (<BUILD_CODE>)`, stamped into
# internal/buildinfo.
#   RELEASE    the last released version, from version.txt (arrives with
#              m2.s4; without it the binary reads "dev")
#   SHA        short HEAD commit, plus ".dirty" when `git status --porcelain`
#              reports anything (untracked files included)
#   BUILD_CODE commits reachable from HEAD (a shallow clone undercounts)
RELEASE       := $(strip $(shell cat version.txt 2>/dev/null))
GIT_SHA       := $(shell git rev-parse --short HEAD 2>/dev/null)
GIT_DIRTY     := $(shell git status --porcelain 2>/dev/null)
SHA           := $(if $(GIT_SHA),$(GIT_SHA)$(if $(GIT_DIRTY),.dirty))
BUILD_CODE    := $(shell git rev-list --count HEAD 2>/dev/null)
BUILDINFO_PKG := github.com/lolay/passbroker/internal/buildinfo
LDFLAGS       := -X $(BUILDINFO_PKG).Version=$(RELEASE) \
                 -X $(BUILDINFO_PKG).Sha=$(SHA) \
                 -X $(BUILDINFO_PKG).BuildCode=$(BUILD_CODE)

# The session/v1 contract and its tools. Redocly is pinned in package.json and
# its lockfile; oasdiff here, run with `go run` so it shares no dependency with
# go.mod; oapi-codegen is a go.mod tool. The paths are also in scripts/.
OPENAPI    := openapi/session-v1.yaml
GEN_CONFIG := internal/broker/gen/oapi-codegen.yaml
GEN_OUT    := internal/broker/gen/types.gen.go
OASDIFF    := go run github.com/oasdiff/oasdiff@v1.46.0
REDOCLY    := node_modules/.bin/redocly
NPM_STAMP  := node_modules/.package-lock.json
export REDOCLY_TELEMETRY := off
export REDOCLY_SUPPRESS_UPDATE_NOTICE := true

# MODE picks the triage profile for `make doctor` (default | release);
# STRICT=1 makes its warnings fail.
MODE ?= default
STRICT ?=

# Flags for `make fake-run`, such as FAKE_ARGS="--listen 0.0.0.0:8787 --tls".
FAKE_ARGS ?=

# Maximum recent runs to fetch for the gh-runs-* targets.
GH_LIMIT ?= 50

# Remote-mutating targets sit under `##@ Danger` and refuse to run until their
# CONFIRM_* variable is set. Usage: $(call confirm,CONFIRM_NAME,what it does)
confirm = @if [ -z "$($(1))" ]; then \
  printf 'Refusing to run "make %s": %s\nRe-run with %s=1.\n' "$@" "$(2)" "$(1)"; \
  exit 1; \
fi

# The release targets exist so the verb set is complete; their scripts arrive
# with m2.s4. Until then they fail, never succeed silently.
not_yet = @echo 'make $@: lands with m2.s4' >&2; exit 1

##@ Develop

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z0-9_.-]+:.*?##/ {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2} /^##@/ {printf "\n\033[1m%s\033[0m\n", substr($$0,5)}' $(MAKEFILE_LIST)

init: $(NPM_STAMP) ## Download Go modules and npm packages, the tools included
	go mod download

doctor: ## Check the dev environment with triage (MODE=default|release, STRICT=1)
	@if ! command -v triage >/dev/null 2>&1; then \
	  echo "triage not found (brew install lolay/tap/triage)" >&2; exit 1; \
	fi
	triage --profile "$(MODE)" $(if $(filter 1,$(STRICT)),--strict)

build: ## Compile every command into bin/, stamped with the build version
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/ ./cmd/...

lint: openapi-lint openapi-compat generate-check ## Static checks: the contract, format and go.mod drift, go vet, golangci-lint
	go tool golangci-lint fmt --diff
	go mod tidy -diff
	go vet ./...
	go tool golangci-lint run

format: ## Auto-fix formatting (gofmt, goimports) and tidy go.mod
	go tool golangci-lint fmt
	go mod tidy

test: ## Run all tests (race detector on; prints per-package coverage)
	go test -race -cover ./...

vuln: ## Scan for known vulnerabilities (govulncheck)
	go tool govulncheck ./...

ci: build lint test vuln openapi-breaking ## Full pre-push gate: build, lint, test, vuln, openapi-breaking (what CI runs)

pre-commit: ci ## Local gate before committing or pushing (alias of ci)

clean: ## Remove build artifacts (bin/, dist/)
	rm -rf $(BIN_DIR) $(DIST_DIR)

##@ Contract

generate: ## Write the Go types from the OpenAPI document
	go tool oapi-codegen -config $(GEN_CONFIG) -o $(GEN_OUT) $(OPENAPI)

generate-check: ## Fail if `make generate` would change the Go types; writes nothing
	scripts/check-generated.sh

openapi-lint: $(NPM_STAMP) ## Lint the OpenAPI document (Redocly)
	$(REDOCLY) lint

openapi-compat: ## Check compat.yaml against the document's info.version
	scripts/check-compat.sh

openapi-breaking: ## Fail on a change that breaks the last release tag (oasdiff)
	scripts/check-breaking.sh $(OASDIFF)

# Installs exactly what package-lock.json pins, again when either file changes.
$(NPM_STAMP): package.json package-lock.json
	npm ci --include=dev --ignore-scripts --no-fund --no-audit

##@ Fake broker

fake-run: build ## Serve the fake broker on 127.0.0.1:8787 (FAKE_ARGS="--scenario ...")
	$(BIN_DIR)/fakebroker $(FAKE_ARGS)

##@ GitHub

gh-runs-list: ## List this repo's in-flight Actions runs (status != completed)
	@out=$$(gh run list --limit $(GH_LIMIT) \
	  --json status,workflowName,headBranch,event,url \
	  --jq '.[] | select(.status != "completed") | "  \(.status)\t\(.workflowName)\t\(.headBranch)\t\(.event)\t\(.url)"' 2>&1) \
	  || { printf '  \033[33m⚠\033[0m gh run list failed (auth? run `gh auth login`)\n'; exit 0; }; \
	if [ -z "$$out" ]; then printf '  \033[2mno active runs\033[0m\n'; \
	else printf '%s\n' "$$out" | column -t -s "$$(printf '\t')"; fi

gh-runs-watch: ## Watch this repo's in-flight Actions runs until each completes
	@ids=$$(gh run list --limit $(GH_LIMIT) --json status,databaseId \
	  --jq '.[] | select(.status != "completed") | .databaseId' 2>/dev/null) \
	  || { printf '  \033[33m⚠\033[0m gh run list failed (auth? run `gh auth login`)\n'; exit 0; }; \
	if [ -z "$$ids" ]; then printf '  \033[2mno active runs\033[0m\n'; exit 0; fi; \
	for id in $$ids; do \
	  gh run watch "$$id" --compact || printf '  \033[33m⚠\033[0m watch failed for run %s\n' "$$id"; \
	done

gh-runs-status: ## Show pass/skip/fail of the last completed run per workflow
	@out=$$(gh run list --limit $(GH_LIMIT) \
	  --json conclusion,workflowName,headBranch,url,status,updatedAt \
	  --jq '[.[] | select(.status == "completed")] | group_by(.workflowName) | map(sort_by(.updatedAt) | last) | sort_by(.updatedAt) | .[] | (now - (.updatedAt | fromdateiso8601)) as $$age | "\(.conclusion)\t\(.workflowName)\t\(.headBranch)\t\(.url)\t\($$age | floor)"' \
	  2>&1) \
	  || { printf '  \033[33m⚠\033[0m gh run list failed (auth? run `gh auth login`)\n'; exit 0; }; \
	if [ -z "$$out" ]; then printf '  \033[2mno completed runs\033[0m\n'; exit 0; fi; \
	esc=$$(printf '\033'); \
	printf '%s\n' "$$out" | while IFS=$$'\t' read -r conclusion name branch url age_secs; do \
	  if [ "$$conclusion" = "success" ]; then mark="ok"; \
	  elif [ "$$conclusion" = "skipped" ] || [ "$$conclusion" = "neutral" ]; then mark="skip"; \
	  else mark="fail"; fi; \
	  if [ "$$age_secs" -lt 60 ]; then age="$${age_secs}s"; \
	  elif [ "$$age_secs" -lt 3600 ]; then age="$$((age_secs / 60))m"; \
	  elif [ "$$age_secs" -lt 86400 ]; then age="$$((age_secs / 3600))h"; \
	  else age="$$((age_secs / 86400))d"; fi; \
	  printf '%s\t%s\t%s\t%s\t%s\n' "$$mark" "$$name" "$$branch" "$$age" "$$url"; \
	done | column -t -s "$$(printf '\t')" \
	| sed -e "s/^ok  /$${esc}[32m✓$${esc}[0m   /" \
	      -e "s/^skip/$${esc}[2m-$${esc}[0m   /" \
	      -e "s/^fail/$${esc}[31m✗$${esc}[0m   /" \
	      -e 's/^/  /'

##@ Release

bump: ## Bump the version (LEVEL=patch|minor|major); lands with m2.s4
	$(not_yet)

##@ Danger

publish-formula: ## Push the Homebrew formula (CONFIRM_PUBLISH_FORMULA=1); lands with m2.s4
	$(call confirm,CONFIRM_PUBLISH_FORMULA,it commits to lolay/homebrew-tap)
	$(not_yet)

publish-scoop: ## Push the Scoop manifest (CONFIRM_PUBLISH_SCOOP=1); lands with m2.s4
	$(call confirm,CONFIRM_PUBLISH_SCOOP,it commits to lolay/scoop-bucket)
	$(not_yet)

release: ## Publish the GitHub release (CONFIRM_RELEASE=1); lands with m2.s4
	$(call confirm,CONFIRM_RELEASE,it publishes a GitHub release for the current tag)
	$(not_yet)
