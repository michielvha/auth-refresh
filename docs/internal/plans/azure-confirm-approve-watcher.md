---
status: complete
status_description: "All criteria met in R-4 (7dbd442) including Linux browser-e2e CI run 46803623335; PR #27 ready for merge."
branch: fix/azure-confirm-approve-watcher
issue: https://github.com/michielvha/auth-refresh/issues/15
goal: "Azure CLI device-code login completes automatically after an Okta MFA tap on both Microsoft confirmation page variants."
covers:
  - skills/auth-refresh/references/workflow.md
  - internal/lane/lane_e2e_test.go
  - scripts/test_workflow.py
---

# Plan: Azure CLI confirm watcher for Approve sign-in page

Update the Azure CLI post-MFA confirmation watcher and workflow instructions so the agent automatically confirms both the legacy "Are you trying to sign in to Microsoft Azure CLI?" page and the newer "Approve sign-in on another device" page, backed by automated browser and workflow script tests.

## Context

### Owner summary

Microsoft replaced the Azure CLI device-code confirmation screen on `login.microsoftonline.com/login.srf` with a page titled "Approve sign-in on another device" that renders two `<input>` buttons, `Approve` and `This wasn't me`, instead of the older "Are you trying to sign in to Microsoft Azure CLI?" heading with `#idSIButton9`. Because the documented watcher in `skills/auth-refresh/references/workflow.md` only matches "trying to sign in" and clicks `#idSIButton9`, `az login` hangs after the owner answers the Okta MFA tap until someone intervenes manually.

This feature updates the workflow instructions and background watcher snippet in `skills/auth-refresh/references/workflow.md` to recognize both confirmation variants, clicking `#idSIButton9` on the legacy page and `input[value="Approve"]` on the new page while never clicking `This wasn't me`. It adds a `/confirm-approve` fixture and browser end-to-end test in `internal/lane/lane_e2e_test.go`, plus a shell-level workflow test in `scripts/test_workflow.py` that extracts and executes the exact watcher snippet from `workflow.md` against stubbed lane responses for both variants.

No Go runtime code in `internal/lane` or `cmd/auth-refresh` matches Microsoft confirmation pages, so the binary itself is unchanged. Cutting a new release tag happens automatically via CI on merge to `main`, and bumping the `auth-refresh` pin in `michielvha/vh-adlc` plus running a live `start az` with an owner Okta MFA tap are out of scope for this repository's PR and remain separate post-merge steps.

No checks have been executed yet for this change; validation is planned through `python3 -m unittest discover -s scripts -p 'test_*.py'` and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`. Independent spec review R-2 at `39fa66a` returned no findings (model identity unattested); this spec is awaiting owner acceptance. Acceptance authorizes task breakdown and implementation on a feature branch; shipping, merging, releasing, and cross-repository pin updates remain separate approvals.

### Background

**Harm statement:** Every unattended or remote Azure CLI login refresh fails after the owner taps the Okta MFA push whenever Microsoft serves the "Approve sign-in on another device" screen. `az login --use-device-code` polls until the device code expires (about 15 minutes, per `skills/auth-refresh/references/workflow.md:304`), leaving the session dead and forcing the owner to diagnose the stall and manually run a click command. The problem does not heal on its own. The simplest alternative without updating the watcher and adding tests would be to document a manual fallback instructing the operator to inspect a screenshot and run `click input[value="Approve"]` after every tap, or to edit the workflow text without test coverage. Updating the watcher and backing it with tests beats both alternatives because removing the post-tap deadlock is the core reason the watcher exists (`skills/auth-refresh/references/workflow.md:165-178`), and automated tests prevent a regression in the bash matcher or selector from going unnoticed.

Current repository state observed on `main`:
- `skills/auth-refresh/references/workflow.md:156` lists only `Microsoft "Are you trying to sign in to Microsoft Azure CLI?"` and `Click #idSIButton9` in the after-tap table.
- `skills/auth-refresh/references/workflow.md:169-175` polls `auth-refresh lane send <lane> '{"action":"text"}'` every 3 seconds for up to 60 iterations, matching only `grep -qi "trying to sign in"` and clicking `#idSIButton9`.
- `skills/auth-refresh/references/workflow.md:224` lists only `"Are you trying to sign in..."` in the `type azure` page list.
- `internal/lane/lane_e2e_test.go:58` defines `/confirm` with `<h1>Are you trying to sign in to Microsoft Azure CLI?</h1><input type="submit" id="idSIButton9" value="Continue">`, and line 235 checks `/confirm` in the passive status/whoami loop.
- No production Go file under `cmd/` or `internal/` matches Microsoft confirmation page text or `#idSIButton9` (verified with `grep -rnE 'trying to sign in|idSIButton9' cmd internal skills scripts README.md`).

## Scope

In scope:
- Update `skills/auth-refresh/references/workflow.md` in three places: the after-tap table (line 156), the background confirmation watcher snippet (lines 169-175), and the `type azure` page list (line 224).
- Add a `/confirm-approve` page fixture to `internal/lane/lane_e2e_test.go`, include it in the passive status/whoami test table, and add an end-to-end subtest verifying both confirmation pages click their respective confirm button and never click `This wasn't me`.
- Add a test in `scripts/test_workflow.py` that extracts the confirmation watcher bash snippet directly from `skills/auth-refresh/references/workflow.md` and executes it against a stub `auth-refresh` command for both page variants and a non-matching page.

Out of scope:
- Changes to production Go code in `cmd/` or `internal/` (none currently parses Microsoft confirm pages).
- Bumping the `auth-refresh` plugin pin in `michielvha/vh-adlc`'s `.claude-plugin/marketplace.json` (separate repository, handled after a new release is cut).
- Running a live `start az` against Microsoft and Okta on the host (requires an owner MFA tap and runs after release/update on the target host).

## Design

### Workflow documentation (`skills/auth-refresh/references/workflow.md`)

1. **After-tap table (line 156):** Update the `az device code` row to name both Microsoft screens: `"Are you trying to sign in to Microsoft Azure CLI?"` (click `#idSIButton9`) and `"Approve sign-in on another device"` (click `input[value="Approve"]`, never `This wasn't me`).
2. **Background watcher snippet (lines 169-175):** Capture one `text` response per iteration into a shell variable so each poll makes a single socket call to the lane, then branch:
   - If the output matches `trying to sign in` (case-insensitive), send `{"action":"click","selector":"#idSIButton9"}`. Only echo `clicked confirm` and `break` if the click command exits 0.
   - Else if the output matches `approve sign-in on another device` (case-insensitive), send `{"action":"click","selector":"input[value=\"Approve\"]"}`. Only echo `clicked confirm` and `break` if the click command exits 0.
   - Never match or click `This wasn't me`.
   - Keep the 60-iteration, 3-second sleep bound (3 minutes total).
3. **`type azure` page list (line 224):** Add a bullet for `"Approve sign-in on another device"` instructing the agent to click `input[value="Approve"]` (or let the watcher do it) and never click `This wasn't me`, noting that `<input>` button labels do not appear in `text` output.

### Failure, concurrency, and compatibility behavior

- **Concurrent lane calls:** The watcher runs concurrently with the background `az login` CLI process and any agent inspection. The lane server serializes all `POST /cmd` calls with `s.mu` (`internal/lane/server.go:428-430`), so a poll cannot interleave mid-click with another lane command.
- **Partial failure / retry:** If the page text appears slightly before the button is clickable and the `click` command exits non-zero, gating `break` on the click's exit status causes the loop to retry on the next 3-second poll instead of exiting prematurely without clicking.
- **Replay / idempotency:** Once the confirm click succeeds, the loop breaks immediately so it does not click a second time. If Microsoft serves the legacy page, the `#idSIButton9` branch still fires unchanged.
- **Upgrade / rollback:** Because the change is confined to the skill workflow reference and tests, upgrading or rolling back requires no state migration or binary protocol change.

### Tests

1. **`internal/lane/lane_e2e_test.go`:**
   - Update `/confirm` in `idpPages` so clicking `#idSIButton9` navigates deterministically to `/appverify` (for example `<input type="submit" id="idSIButton9" value="Continue" onclick="location.href='/appverify'">`), and add `/appverify` and `/rejected` pages to `idpPages`.
   - Add `/confirm-approve` to `idpPages` with `<h1>Approve sign-in on another device</h1><input type="submit" value="Approve" onclick="location.href='/appverify'"><input type="button" value="This wasn't me" onclick="location.href='/rejected'">`. Using deterministic page navigation paired with `waiturl` instead of an unawaited `fetch()` avoids a timing race after `Click()` returns.
   - Add `{"/confirm-approve", false, false}` to the passive status/whoami table at lines 227-239.
   - Add a subtest in `TestLaneEndToEnd` that navigates to `/confirm` and `/confirm-approve`, verifies the `text` response matches the respective watcher pattern, clicks the corresponding selector (`#idSIButton9` or `input[value="Approve"]`), waits for `/appverify` with `waiturl`, and asserts that `/appverify` hit count incremented for each variant while `/rejected` hit count stayed `0`.
2. **`scripts/test_workflow.py`:**
   - Extract the confirmation watcher bash snippet from `skills/auth-refresh/references/workflow.md` (locating the fenced bash block containing `clicked confirm`), substitute a test lane name for `<lane>`, and run it with a stub `auth-refresh` executable on `PATH` and `sleep` replaced by a no-op stub:
     - Case 1 (legacy confirm): poll 1 returns non-matching text (`{"ok":true,"text":"Signing in..."}`) with no click; poll 2 returns `{"ok":true,"text":"Are you trying to sign in to Microsoft Azure CLI?"}` -> verifies the stub received one `click` with `#idSIButton9` and output includes `clicked confirm`.
     - Case 2 (Approve sign-in): poll 1 returns non-matching text (`{"ok":true,"text":"Signing in..."}`) with no click; poll 2 returns `{"ok":true,"text":"Approve sign-in on another device"}` -> verifies the stub received one `click` with `input[value="Approve"]`, never received `This wasn't me`, and output includes `clicked confirm`.
     - Case 3 (click retry): poll 1 returns Approve text and fails the `click` command (exit 1); poll 2 returns Approve text and succeeds on `click` (exit 0) -> verifies the watcher retries and outputs `clicked confirm` on poll 2.
     - Case 4 (non-matching page): every poll returns non-matching text (`{"ok":true,"text":"Signing in..."}`) -> verifies zero `click` calls and no `clicked confirm` output across all 60 iterations.

### Release path

This change affects the `auth-refresh` plugin files (`skills/auth-refresh/references/workflow.md`). Merging to `main` runs `.github/workflows/ci.yml` (`verify` and `browser-e2e`), which then runs `version` and triggers `.github/workflows/release.yml` on tag push to publish a release and update `auth-refresh.lock.json` and plugin manifests. Updating the downstream marketplace pin in `michielvha/vh-adlc` is tracked separately after publication.

## Acceptance Criteria

- [x] AC-01: `skills/auth-refresh/references/workflow.md` documents both "Are you trying to sign in to Microsoft Azure CLI?" (`#idSIButton9`) and "Approve sign-in on another device" (`input[value="Approve"]`, never `This wasn't me`) in the after-tap table, the background confirmation watcher, and the `type azure` page list.
      Evidence: inspected `skills/auth-refresh/references/workflow.md:156,169-179,228-229` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'` (9 tests OK, watcher block extracted cleanly).
- [x] AC-02: Executing the documented confirmation watcher snippet from `skills/auth-refresh/references/workflow.md` clicks `#idSIButton9` on the legacy confirm text, clicks `input[value="Approve"]` on "Approve sign-in on another device", never clicks `This wasn't me`, and retries if a click fails before breaking on success.
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'`, working tree before T2 commit, Ran 9 tests OK including `test_confirm_watcher_handles_both_variants_retry_and_non_matching` (legacy confirm, Approve sign-in, click retry, and all-non-matching cases).
- [x] AC-03: In a real headless Chromium lane against the local fake IdP, the `/confirm-approve` page is left untouched by passive `status`/`whoami`, and clicking `input[value="Approve"]` triggers the approve outcome while the `This wasn't me` button is never triggered.
      Evidence: GitHub Actions `browser-e2e` run `46803623335` job `143196020075` (`7dbd442`), `TestLaneEndToEnd/status_and_whoami_leave_/confirm-approve_untouched` and `TestLaneEndToEnd/azure_confirm_watcher_variants_click_confirm_and_never_reject` (`legacy_confirm` and `approve_sign-in`) passed on Linux amd64 Chromium; confirmed in R-4.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Inspect `skills/auth-refresh/references/workflow.md` after-tap table, watcher block, and `type azure` page list; verify both variants and the reject warning are present and `scripts/test_workflow.py` extracts the watcher block without error. |
| AC-02 | `python3 -m unittest discover -s scripts -p 'test_*.py'` executes the watcher snippet extracted from `skills/auth-refresh/references/workflow.md` against stubbed responses for legacy confirm (non-matching poll 1, matching poll 2), Approve sign-in (non-matching poll 1, matching poll 2), click-retry, and all-non-matching (zero clicks, no `clicked confirm`) cases and passes. |
| AC-03 | `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/` exercises `/confirm` and `/confirm-approve` in the passive status/whoami loop and confirm-click subtest, waiting for `/appverify` via `waiturl` and asserting `/appverify` hit count incremented for both variants while `/rejected` hit count stayed `0`. |

## Tasks

- [x] T1 `scripts/test_workflow.py` - add failing watcher test extracting the confirmation watcher block from `skills/auth-refresh/references/workflow.md` for legacy confirm, Approve sign-in, click retry, and non-matching page cases; `python3 -m unittest discover -s scripts -p 'test_*.py'` fails because `workflow.md` does not handle Approve sign-in or click retry yet (AC-01, AC-02)
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'` failed on `test_confirm_watcher_handles_both_variants_retry_and_non_matching` with `AssertionError: 'clicked confirm' not found in ''` on the Approve sign-in case.
- [x] T2 `skills/auth-refresh/references/workflow.md` - update the after-tap table, confirmation watcher snippet, and `type azure` page list to support both confirmation variants without clicking `This wasn't me`; `python3 -m unittest discover -s scripts -p 'test_*.py'` passes (AC-01, AC-02)
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'` passed (Ran 9 tests OK).
- [x] T3 `internal/lane/lane_e2e_test.go` - add `/confirm-approve`, `/appverify`, and `/rejected` fixtures, deterministic navigation on `/confirm` and `/confirm-approve`, passive status/whoami coverage for `/confirm-approve`, and the confirm-click subtest; `TMPDIR=/tmp go test -count=1 ./...` and `go vet ./...` and `golangci-lint run` pass, and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/` passes where a verified browser runtime is available (AC-03)
      Evidence: `TMPDIR=/tmp go test -count=1 ./...`, `go vet ./...`, `golangci-lint run` (0 issues), and `python3 -m unittest discover -s scripts -p 'test_*.py'` (9 tests OK) passed; `TestLaneEndToEnd` skipped locally on macOS arm64 (managed browser runtime lock covers Linux amd64, verified in CI `browser-e2e` job).

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-01 | R-1 | spec | `f74a71a` | unknown | procedural | 3 should-fix findings (0 blocking); revising before acceptance |
| 2026-12-01 | R-2 | spec | `39fa66a` | unknown | procedural | clean (NO FINDINGS) |
| 2026-12-01 | R-2 | spec | `39fa66a` | n/a | n/a | accepted by owner |
| 2026-12-01 | R-3 | implementation | `9560758` | unknown | procedural | AC-01, AC-02 met; AC-03 not verified locally (Linux browser-e2e pending) |
| 2026-12-02 | R-4 | implementation | `7dbd442` | unknown | procedural | all criteria met (AC-01, AC-02 local; AC-03 verified via Linux browser-e2e CI run 46803623335) |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Design > Tests, Scope
EVIDENCE: internal/lane/lane_e2e_test.go:58 defines /confirm as `<h1>Are you trying to sign in to Microsoft Azure CLI?</h1><input type="submit" id="idSIButton9" value="Continue">` with no form or onclick handler. Design > Tests item 1 specifies adding /confirm-approve to idpPages without updating /confirm, then specifies a subtest that navigates to both /confirm and /confirm-approve, clicks #idSIButton9 or input[value="Approve"], and asserts that the approve action fired (hit count incremented or landed on /appverify).
PROPOSAL: Update Design > Tests item 1 to either add an observable approve handler or form navigation to /confirm as well, or state explicitly that /confirm only verifies text matching and a successful #idSIButton9 click while /confirm-approve asserts approve and reject hit counts.

FINDING: F-02
KIND: judgement
SEVERITY: should-fix
WHERE: Design > Tests
EVIDENCE: Design > Tests item 1 suggests `<input type="submit" value="Approve" onclick="fetch('/approved')">` on /confirm-approve and asserting `idp.count(...)` after clicking. internal/lane/server.go:471-472 implements click via Playwright Click(), which resolves before an asynchronous fetch() reaches fakeIdP, creating a race in browser-e2e.
PROPOSAL: Specify a deterministic completion mechanism in Design > Tests item 1, such as form or location.href navigation to /appverify paired with waiturl (and a /appverify entry in idpPages), instead of an unawaited fetch('/approved').

FINDING: F-03
KIND: factual
SEVERITY: should-fix
WHERE: Scope, Design > Tests, Test Plan
EVIDENCE: Scope promises a scripts/test_workflow.py test covering "both page variants and a non-matching page", but Design > Tests item 2 and the AC-02 row of Test Plan define only legacy confirm (poll 2), Approve sign-in (poll 2), and click-retry cases, without specifying what poll 1 returns or asserting that a non-matching page never triggers a click. A broken watcher that clicks unconditionally could pass Cases 1 and 2.
PROPOSAL: Add an explicit non-matching page case to Design > Tests item 2 and the AC-02 row of Test Plan verifying zero click calls and no "clicked confirm" output, and state that poll 1 in Cases 1 and 2 returns non-matching text with no click.

### R-2

NO FINDINGS

### R-3

CRITERION: AC-01 `skills/auth-refresh/references/workflow.md` documents both "Are you trying to sign in to Microsoft Azure CLI?" (`#idSIButton9`) and "Approve sign-in on another device" (`input[value="Approve"]`, never `This wasn't me`) in the after-tap table, the background confirmation watcher, and the `type azure` page list.
VERDICT: met
EVIDENCE: Inspected `skills/auth-refresh/references/workflow.md:156,169-179,228-229` and ran `python3 -m unittest discover -s scripts -p 'test_*.py' -v`, `9560758ada51535212b38cc86fc550306782451e`, all three locations document both variants with their selectors and the warning never to click "This wasn't me" and 9 of 9 tests passed with the watcher block extracted cleanly, no limitations.

CRITERION: AC-02 Executing the documented confirmation watcher snippet from `skills/auth-refresh/references/workflow.md` clicks `#idSIButton9` on the legacy confirm text, clicks `input[value="Approve"]` on "Approve sign-in on another device", never clicks `This wasn't me`, and retries if a click fails before breaking on success.
VERDICT: met
EVIDENCE: Ran `python3 -m unittest discover -s scripts -p 'test_*.py' -v` and inspected `scripts/test_workflow.py:29-129`, `9560758ada51535212b38cc86fc550306782451e`, 9 of 9 tests passed including `test_confirm_watcher_handles_both_variants_retry_and_non_matching` covering legacy confirm, Approve sign-in, click failure retry, and 60 non-matching polls against the extracted `workflow.md` snippet, uses a stubbed `auth-refresh` CLI and no-op `sleep`.

CRITERION: AC-03 In a real headless Chromium lane against the local fake IdP, the `/confirm-approve` page is left untouched by passive `status`/`whoami`, and clicking `input[value="Approve"]` triggers the approve outcome while the `This wasn't me` button is never triggered.
VERDICT: not verified
EVIDENCE: Inspected `internal/lane/lane_e2e_test.go:58-61,239,280-313` and ran `TMPDIR=/tmp go test -count=1 ./...`, `go vet ./...`, and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, `9560758ada51535212b38cc86fc550306782451e`, unit tests and `go vet` passed and the E2E subtests exist and compile, but `TestLaneEndToEnd` failed at `lane_e2e_test.go:138` because Playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js missing`) so headless Chromium execution was not observed.

### R-4

CRITERION: AC-01 `skills/auth-refresh/references/workflow.md` documents both "Are you trying to sign in to Microsoft Azure CLI?" (`#idSIButton9`) and "Approve sign-in on another device" (`input[value="Approve"]`, never `This wasn't me`) in the after-tap table, the background confirmation watcher, and the `type azure` page list.
VERDICT: met
EVIDENCE: Inspected `skills/auth-refresh/references/workflow.md:156,169-179,228-229` and ran `python3 -m unittest discover -s scripts -p 'test_*.py' -v`, `7dbd442b83ad3a002a9097944067bef359b20c5a`, all three locations document both confirmation variants with `#idSIButton9` and `input[value="Approve"]` plus the warning never to click "This wasn't me" and 9 of 9 tests passed with the watcher block extracted cleanly, no limitations.

CRITERION: AC-02 Executing the documented confirmation watcher snippet from `skills/auth-refresh/references/workflow.md` clicks `#idSIButton9` on the legacy confirm text, clicks `input[value="Approve"]` on "Approve sign-in on another device", never clicks `This wasn't me`, and retries if a click fails before breaking on success.
VERDICT: met
EVIDENCE: Ran `python3 -m unittest discover -s scripts -p 'test_*.py' -v` and inspected `scripts/test_workflow.py:29-129`, `7dbd442b83ad3a002a9097944067bef359b20c5a`, 9 of 9 tests passed including `test_confirm_watcher_handles_both_variants_retry_and_non_matching` covering legacy confirm, Approve sign-in, click failure retry, and 60 non-matching polls against the extracted `workflow.md` snippet, uses a stubbed `auth-refresh` CLI and no-op `sleep`.

CRITERION: AC-03 In a real headless Chromium lane against the local fake IdP, the `/confirm-approve` page is left untouched by passive `status`/`whoami`, and clicking `input[value="Approve"]` triggers the approve outcome while the `This wasn't me` button is never triggered.
VERDICT: met
EVIDENCE: Inspected `internal/lane/lane_e2e_test.go:58-61,239,280-313`, ran `TMPDIR=/tmp go test -count=1 ./...` and `go vet ./...`, and verified GitHub Actions run `46803623335` job `143196020075` (`browser-e2e`) via `gh run view`, `7dbd442b83ad3a002a9097944067bef359b20c5a`, `headSha` matches the exact commit and `AUTH_REFRESH_E2E=1 go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/` passed on Linux amd64 with Chromium 151.0.7922.34 including `TestLaneEndToEnd/status_and_whoami_leave_/confirm-approve_untouched` and `TestLaneEndToEnd/azure_confirm_watcher_variants_click_confirm_and_never_reject` (`legacy_confirm` and `approve_sign-in`), executed on Linux CI rather than locally on macOS arm64.

## Sources

- [michielvha/auth-refresh#15](https://github.com/michielvha/auth-refresh/issues/15): Problem report, observed Microsoft `Approve sign-in on another device` page markup, selector behavior, and acceptance expectations.
