VERSION ?= dev
VERSION_NO_V := $(patsubst v%,%,$(VERSION))
COMMIT ?= HEAD
REPO ?= nmelo/initech
RELEASE_WORKFLOW ?= Release
FORMULA ?= initech
# The two windows tarballs were MISSING here while .goreleaser.yaml has built
# them all along (goos darwin/linux/windows x goarch amd64/arm64, no ignore
# block) -- so release-assets, which checks that each EXPECTED asset exists and
# never that published EQUALS expected, would print "Release assets verified"
# with windows users getting nothing. Found by shipper, verified independently
# at origin/main before changing. Adding them is a fact correction, not a
# behaviour change.
#
# Still a SUBSET check on purpose. Equality against a HAND-MAINTAINED list is
# worse than subset against one in a specific way: every legitimate matrix
# change reds the gate until someone edits this file, trading a silent miss for
# a noisy false alarm on someone else's schedule -- the same argument that
# dropped the Claude-measuring probes from the release gate. Equality belongs
# with DERIVATION from the goreleaser matrix (ini-ojvm); shipper derives and
# asserts it by hand at gate time until that lands.
EXPECTED_ASSETS := checksums.txt initech_darwin_amd64.tar.gz initech_darwin_arm64.tar.gz initech_linux_amd64.tar.gz initech_linux_arm64.tar.gz initech_windows_amd64.tar.gz initech_windows_arm64.tar.gz
LDFLAGS := -s -w -X github.com/nmelo/initech/cmd.Version=$(VERSION)
REQUIRE_RELEASE_VERSION = test -n "$(VERSION)" && case "$(VERSION)" in v*) ;; *) echo "VERSION must start with v, got $(VERSION)" >&2; exit 1 ;; esac

.PHONY: private-scan release-install-test release-sign-test release-publish-test release-sign release-publish build test test-full test-race integration vet vet-linux lint test-census rig-census template-census short-census lint-test-names lint-test-names-self-test clean release check check-fast install-hooks hooks-check release-tag release-wait release-assets release-verify release-ship

build:
	go build -ldflags "$(LDFLAGS)" -o initech .

test:
	go test ./... -count=1 -short

test-full:
	go test ./... -count=1

# test-race existed, unrun by any gate, for long enough that 7 data races
# accumulated invisibly in the suspend/wake path -- the ini-4bf2 shape again:
# a check nobody runs is not a check. Deliberately NOT in `check` (the
# pre-commit gate): -race roughly doubles the suite's wall clock (measured
# ~209s vs ~120s for the plain full run), and per-commit cost is the wrong
# place to pay it, per the same reasoning that moved slow rig coverage into
# CI (ini-0lko) rather than local hooks. It runs in CI's full-suite job
# instead, where the cost is real but off the critical path of every commit.
#
# It runs as RACE_SHARDS shards one after another, each test in exactly one
# shard, one package at a time (-p 1), then the census checks every test ran
# under -race exactly once. One race binary at a time, holding one shard's
# tests, keeps the peak memory to a fraction of a single `go test -race ./...`.
# Each shard rewrites its own record files, so a rerun needs no cleanup.
# RACE_PROFILE=1 adds shardtests' -profile: each package's heap profile,
# memory samples and exit goroutine dump under race-record/shardK/profile.
RACE_SHARDS ?= 6
RACE_PROFILE ?=
test-race:
	@rc=0; \
	for k in $$(seq 1 $(RACE_SHARDS)); do \
	  go run ./scripts/shardtests run -race $(if $(RACE_PROFILE),-profile )-timeout 30m -shards $(RACE_SHARDS) -shard $$k -out race-record/shard$$k || rc=1; \
	done; \
	go run ./scripts/shardtests census -shards $(RACE_SHARDS) $$(seq -f 'race-record/shard%g' 1 $(RACE_SHARDS)) || rc=1; \
	exit $$rc

integration:
	go test ./... -count=1 -run 'Integ|Watchdog|RenderNotBlocked|DaemonAuth|AddPane_(Success|SetsGoroutines|EventChWired|EnvInjected|GridRecalculated|NoConfigModification)|NoBracketedPaste|WaitsForReady|StashSkipsRetry|ResumesSuspended|ResizeDebounce'

# gofmt-check fails with the list of tracked Go files gofmt would change, so
# formatting never drifts and no later commit has to reformat files it does not
# otherwise touch (ini-e2c). gofmt's stderr is kept: a file that does not parse
# is named here too. A tracked file deleted in the working tree is skipped.
gofmt-check:
	@out=$$(git ls-files '*.go' | while read -r f; do if [ -f "$$f" ]; then printf '%s\n' "$$f"; fi; done | xargs gofmt -l 2>&1); \
	if [ -n "$$out" ]; then \
		echo "gofmt-check: these tracked Go files are not gofmt-clean; run gofmt -w on them:"; \
		echo "$$out"; \
		exit 1; \
	fi

vet:
	go vet ./...

# Cross-platform vet. `go vet` type-checks _test.go files too, so this catches
# a test file that consumes a symbol from a '//go:build !windows' sibling
# without matching the constraint -- twice in two days (ini-vfk, ini-69w).
# It cross-compiles without running anything, so it costs seconds on darwin.
#
# In `check`, therefore in the pre-commit hook: the ini-vfk fix was a manual
# sweep that was correct when run and stale one bead later, because the
# offending file did not exist yet. Manual sweeps rot; a check in the loop
# every commit runs does not. Catching this at COMMIT time on every machine
# beats catching it at TAG time in CI, which is where it cost a release cut.
vet-windows:
	GOOS=windows GOARCH=amd64 go vet ./...

# ini-ibsm: we stopped TESTING linux and windows; we did not stop SHIPPING
# them. Test execution on those platforms is gone, so the only thing standing
# between main and "does not compile for a platform we publish binaries for"
# is a cross-compile check. The ubuntu CI leg used to provide that for linux
# incidentally; removing it would have silently dropped linux compile coverage
# altogether, which is a worse failure than not testing it -- main could go
# un-buildable for linux and nothing would say so until a release.
# Costs seconds, catches build breakage rather than behaviour.
vet-linux:
	GOOS=linux GOARCH=amd64 go vet ./...

lint:
	golangci-lint run ./...

# Reject test names ending in _NoOp / _NoPanic / _DoesNotPanic / _Smoke.
# Names admit "we just call it and see if it crashes" intent — either add
# a real assertion or pick an honest name. Override per-test with
# // lint:test-name-allow <reason> directly above the function. ini-ybe.1.
lint-test-names:
	@bash scripts/lint-test-names.sh

# Self-test the lint script itself (fixture-driven, no impact on the repo).
lint-test-names-self-test:
	@bash scripts/lint-test-names_test.sh

clean:
	rm -f initech

# ini-2x8.8: fail when a test file compiles on one platform and not another
# without a declared exemption. Sits next to vet-windows on purpose -- both
# answer a cross-platform question STATICALLY, so both belong at commit time
# rather than waiting for the CI matrix. vet-windows catches "this file no
# longer compiles there"; test-census catches "this file is no longer THERE".
test-census:
	@go run ./scripts/testcensus

# ini-0lko: fail when an env-gated rig exists that no CI job runs. Sits beside
# test-census for the same reason -- it answers a question about the INVENTORY
# statically, so it belongs at commit time. The composed-rigs job names each rig
# twice (an env: block and a -run selector) and both lists are hand-maintained;
# INITECH_9IMX was never in either for its whole life while the job reported
# green. Derive the answer instead of trusting the list.
rig-census:
	@go run ./scripts/rigcensus

# ini-j0er: fail when a role template teaches an `initech <verb>` the binary
# does not register. Third in the census family and the same class: at 5c9fe45
# the templates taught `initech post` in 11 places while no such command
# existed, and CI was 4/4 green — templates.go compiles and the template tests
# assert TEXT, so nothing linked a taught verb to a registered one. It sits in
# check-fast because it is a static fact about the tree, which means it fires
# at the commit that introduces the mismatch rather than at a release gate.
template-census:
	@go run ./scripts/templatecensus

# ini-p2ve.2: fail when a testing.Short() use is anything but a skip guard.
# CI runs the suite only without -short (the full-suite shards), which covers
# every short test only while -short removes tests and never changes one. A
# lighter variant under -short, or a test that runs only under -short, would
# otherwise run in no CI job. Static, so it sits with the other censuses.
short-census:
	@go run ./scripts/shortcensus

# lint-test-names-self-test is IN the gate (ini-nvpg): it costs 0.18s and it is
# the only thing that verifies the lint script guarding every test name in the
# repo. A self-test that nothing runs is the defect this census exists to find,
# and exempting it would have recorded the gap instead of closing it.
check: hooks-check gofmt-check vet vet-windows vet-linux test-census rig-census template-census short-census lint-test-names lint-test-names-self-test test

# Share the Go cache across checkout directories. The target-specific
# addition reaches check-fast's prerequisites and preserves caller flags.
export GOFLAGS
ifeq ($(filter -trimpath,$(GOFLAGS)),)
check-fast: override GOFLAGS += -trimpath
endif

# check-fast is what the pre-commit hook runs (ini-7ts2): everything in
# `check` that is static -- gofmt, compile, the three vets, the two lints, the
# four censuses -- and NO product tests. Seconds, not minutes. The suite is not
# gone from the loop; it moved to where it was already being run: `make check`
# after every rebase and immediately before every push (root CLAUDE.md rule,
# unchanged), and CI at the pushed sha. The hook comment in
# scripts/hooks/pre-commit says why. `check` itself is unchanged.
check-fast: hooks-check gofmt-check vet vet-windows vet-linux test-census rig-census template-census short-census lint-test-names lint-test-names-self-test
	go build ./...

release:
	@set -eu; \
	TOKEN=$$(gh auth token); \
	GITHUB_TOKEN="$$TOKEN" HOMEBREW_TAP_TOKEN="$$TOKEN" goreleaser release --clean

release-tag:
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	git fetch origin --tags --force; \
	git rev-parse --verify --quiet "$(COMMIT)^{commit}" >/dev/null; \
	if git rev-parse --verify --quiet "refs/tags/$(VERSION)" >/dev/null; then \
		echo "local tag $(VERSION) already exists" >&2; \
		exit 1; \
	fi; \
	if git ls-remote --exit-code --tags origin "refs/tags/$(VERSION)" >/dev/null 2>&1; then \
		echo "remote tag $(VERSION) already exists" >&2; \
		exit 1; \
	fi; \
	git tag -a "$(VERSION)" "$(COMMIT)" -m "$(VERSION)"; \
	git push origin "refs/tags/$(VERSION)"

release-wait:
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	run_id=""; \
	attempt=0; \
	sleep 15; \
	while [ $$attempt -lt 4 ]; do \
		run_id=$$(gh run list --repo "$(REPO)" --workflow "$(RELEASE_WORKFLOW)" --branch "$(VERSION)" --limit 1 --json databaseId --jq '.[0].databaseId'); \
		if [ -n "$$run_id" ] && [ "$$run_id" != "null" ]; then \
			break; \
		fi; \
		attempt=$$((attempt + 1)); \
		sleep 180; \
	done; \
	if [ -z "$$run_id" ] || [ "$$run_id" = "null" ]; then \
		echo "no $(RELEASE_WORKFLOW) workflow found for $(VERSION)" >&2; \
		exit 1; \
	fi; \
	echo "Watching workflow $$run_id for $(VERSION)"; \
	gh run watch "$$run_id" --repo "$(REPO)" --interval 180 --exit-status

release-assets:
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	asset_names=$$(mktemp); \
	tmpdir=$$(mktemp -d); \
	trap 'rm -f "$$asset_names"; rm -rf "$$tmpdir"' EXIT HUP INT TERM; \
	gh release view "$(VERSION)" --repo "$(REPO)" --json assets --jq '.assets[].name' > "$$asset_names"; \
	for asset in $(EXPECTED_ASSETS); do \
		if ! grep -Fx "$$asset" "$$asset_names" >/dev/null; then \
			echo "missing release asset: $$asset" >&2; \
			cat "$$asset_names" >&2; \
			exit 1; \
		fi; \
	done; \
	gh release download "$(VERSION)" --repo "$(REPO)" --pattern checksums.txt --dir "$$tmpdir"; \
	test -s "$$tmpdir/checksums.txt"; \
	echo "Release assets verified for $(VERSION)"

# Sign and notarise the draft's darwin binaries on the release Mac: the Developer
# ID identity in its keychain, and INITECH_CONFIG naming the initech.yaml whose
# app_store_connect block holds the notarising key's path.
release-sign:
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	if [ -z "$(INITECH_CONFIG)" ]; then echo "release-sign needs INITECH_CONFIG=<initech.yaml with app_store_connect>" >&2; exit 1; fi; \
	bash scripts/release/sign_notarize.sh "$(VERSION)" --config "$(INITECH_CONFIG)"

# Publish the signed draft, then push the tap formula with the signed checksums.
release-publish:
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	bash scripts/release/publish_signed.sh "$(VERSION)"

# The publish step's tests: fake gh and codesign, a local repository as the tap.
release-publish-test:
	python3 scripts/release/test_publish_signed.py

release-verify: release-wait release-assets release-sign release-publish
	@set -eu; \
	$(REQUIRE_RELEASE_VERSION); \
	brew update; \
	if ! brew cat "$(FORMULA)" | grep -F 'version "$(VERSION_NO_V)"' >/dev/null; then \
		echo "brew formula $(FORMULA) not updated to $(VERSION_NO_V)" >&2; \
		exit 1; \
	fi; \
	bash scripts/release/brew_upgrade_bounded.sh; \
	actual_version=$$(initech version); \
	if [ "$$actual_version" != "initech $(VERSION_NO_V)" ]; then \
		echo "initech version mismatch: $$actual_version" >&2; \
		exit 1; \
	fi

release-ship: test release-tag release-verify
	@echo "Mechanical release steps completed for $(VERSION)"

# The install step's tests: a fake brew and a temp prefix, no network, no real Cellar.
release-install-test:
	python3 scripts/release/test_keg_install.py

# The signing step's tests: fake gh, codesign and notarytool; no keychain, no Apple service.
release-sign-test:
	python3 scripts/release/test_sign_notarize.py

# Activation, not installation (ini-3nzc): the hook itself is VERSIONED at
# scripts/hooks/pre-commit -- one source of truth instead of a copy per clone
# that 6 of 8 fleet checkouts never made. This target just points git at it.
install-hooks:
	@git config core.hooksPath scripts/hooks && \
	  echo "core.hooksPath -> scripts/hooks (versioned pre-commit and reference-transaction active)"

# private-scan: the whole-tree report of terms that belong only to a private
# rig (scripts/private-scan.sh --tree). The commit guard is the versioned
# reference-transaction hook, which scans the commits each branch update
# brings that are not on any remote; this reads every tracked file, for the
# release step and after a cleanup. It prints path:line and the pattern's
# number, never the text, and exits 1 on a hit or with no list at
# ~/.config/initech/private-terms.
private-scan:
	@sh scripts/private-scan.sh --tree

# hooks-check (ini-3nzc): fails make check loudly when the invoking checkout
# has no hook wiring. WIRING check only -- cheap enough to run every time.
# The INVOCATION proof (a failing hook must block a commit) lives in
# internal/git's hook tests and in the per-checkout acceptance probe; an
# installed-but-never-invoked hook is the presence-trap in git costume.
#
# Two accepted wirings: core.hooksPath -> scripts/hooks (the ini-3nzc way),
# or an executable pre-commit in the resolved hooks dir (grandfathered hand
# installs). NOTE the submodule trap in the failure text: src/.git here is a
# FILE, so the hooks dir lives under .git/modules/<agent>/src/hooks in the
# WORKSPACE repo -- six agents read "install the hook", looked at src/.git,
# and reasonably concluded hooks were not installable.
hooks-check:
	@if [ "$$(git config core.hooksPath)" = "scripts/hooks" ]; then \
	  :; \
	elif [ -x "$$(git rev-parse --git-path hooks)/pre-commit" ]; then \
	  :; \
	else \
	  echo ""; \
	  echo "hooks-check: THIS CHECKOUT HAS NO PRE-COMMIT HOOK WIRING."; \
	  echo ""; \
	  echo "  Commits here can push code that fails 'make check' (this is how a"; \
	  echo "  release-gating red main shipped: ini-3nzc). Fix, one command:"; \
	  echo ""; \
	  echo "      make install-hooks"; \
	  echo ""; \
	  echo "  (Sets core.hooksPath to the VERSIONED scripts/hooks. Note: src/.git"; \
	  echo "  is a gitfile in this fleet's submodule layout -- the old hooks dir is"; \
	  echo "  at .git/modules/<agent>/src/hooks in the workspace repo, which is why"; \
	  echo "  looking for src/.git/hooks made hooks seem uninstallable.)"; \
	  echo ""; \
	  echo "  Then verify INVOCATION, not presence: point core.hooksPath at a dir"; \
	  echo "  whose pre-commit is 'exit 1' and confirm an empty commit is BLOCKED,"; \
	  echo "  then run make install-hooks again."; \
	  exit 1; \
	fi
