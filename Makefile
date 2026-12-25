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
        fake-run gh-runs-list gh-runs-watch gh-runs-status bump man snapshot \
        release-check publish-formula publish-scoop release

BIN_DIR := bin
DIST_DIR := dist
MAN_DIR := man

# Build version: `<RELEASE>+<SHA> (<BUILD_CODE>)`, stamped into
# internal/buildinfo.
#   RELEASE    the last released version, from version.txt (only the release
#              step rewrites it; see `make bump`)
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

# Release builds (goreleaser) take these three values from the environment, so
# goreleaser runs only through the targets below that pass them.
# MAKE_LATEST is false only for a release older than the newest one.
MAKE_LATEST ?= true
RELEASE_ENV = RELEASE="$(RELEASE)" SHA="$(SHA)" BUILD_CODE="$(BUILD_CODE)" MAKE_LATEST="$(MAKE_LATEST)"

# The man page is dated by the commit, not by the day it was built, so that
# rebuilding a commit gives the same archives.
MAN_DATE := $(shell TZ=UTC git log -1 --format=%cd --date=format-local:%Y-%m-%d 2>/dev/null)
MAN_FILTER = $(if $(MAN_DATE),sed '1s/"[0-9]\{4\}-[0-9]\{2\}-[0-9]\{2\}"/"$(MAN_DATE)"/',cat)

# goreleaser; a runner without it installed passes the pinned `go run` form,
# e.g. GORELEASER="go run github.com/goreleaser/goreleaser/v2@v2.20.7".
GORELEASER ?= goreleaser

# VERSION names the release (x.y.z, no v prefix) for the publish-* targets.
VERSION ?=

# LEVEL picks the bump for `make bump` (patch | minor | major).
LEVEL ?=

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

man: build ## Write the man page to man/man1/passbroker.1
	@mkdir -p $(MAN_DIR)/man1
	@set -o pipefail; $(BIN_DIR)/passbroker man | $(MAN_FILTER) > $(MAN_DIR)/man1/passbroker.1
	@echo "wrote $(MAN_DIR)/man1/passbroker.1"

clean: ## Remove build artifacts (bin/, dist/, the generated man page)
	rm -rf $(BIN_DIR) $(DIST_DIR) $(MAN_DIR)/man1/passbroker.1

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

bump: ## Bump version.txt and write CHANGELOG.md (LEVEL=patch|minor|major; DRY_RUN=1 previews)
	@case "$(LEVEL)" in \
	  patch|minor|major) ;; \
	  *) echo "LEVEL must be patch, minor or major (make bump LEVEL=patch)" >&2; exit 1 ;; \
	esac
	@case "$(DRY_RUN)" in \
	  ''|0|1) ;; \
	  *) echo "DRY_RUN must be 1, 0 or empty, not '$(DRY_RUN)'" >&2; exit 1 ;; \
	esac
	python3 scripts/bump_version.py $(LEVEL)$(if $(filter 1,$(DRY_RUN)), --dry-run)

snapshot: ## Build every archive and checksums.txt into dist/, publishing nothing
	$(RELEASE_ENV) $(GORELEASER) release --snapshot --clean

release-check: ## Validate .goreleaser.yaml and the changelog fragments
	$(GORELEASER) check
	python3 scripts/changelog.py check

##@ Danger

publish-formula: ## Push the Homebrew formula from dist/ (VERSION=x.y.z CONFIRM_PUBLISH_FORMULA=1)
	$(call confirm,CONFIRM_PUBLISH_FORMULA,it commits to lolay/homebrew-tap)
	@test -n "$(VERSION)" || { echo "VERSION=x.y.z required" >&2; exit 1; }
	scripts/publish-formula.sh "$(VERSION)" $(DIST_DIR)

publish-scoop: ## Push the Scoop manifest from dist/ (VERSION=x.y.z CONFIRM_PUBLISH_SCOOP=1)
	$(call confirm,CONFIRM_PUBLISH_SCOOP,it commits to lolay/scoop-bucket)
	@test -n "$(VERSION)" || { echo "VERSION=x.y.z required" >&2; exit 1; }
	scripts/publish-scoop.sh "$(VERSION)" $(DIST_DIR)

release: ## Publish the GitHub release for the current tag (CONFIRM_RELEASE=1; needs GITHUB_TOKEN)
	$(call confirm,CONFIRM_RELEASE,it publishes a GitHub release for the current tag)
	$(RELEASE_ENV) $(GORELEASER) release --clean
