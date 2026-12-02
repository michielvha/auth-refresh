---
status: complete
status_description: "All criteria met in R-5 (f4b6fd5) including Linux browser-e2e CI run 46803623064; PR #29 ready for merge."
branch: fix/lane-ambiguous-match-guard
issue: https://github.com/michielvha/auth-refresh/issues/17
goal: "Selector actions and clicktext fail with match count and sample labels when multiple elements match unless an explicit index is provided, and clicktext supports exact matching."
covers:
  - internal/lane/lane.go
  - internal/lane/server.go
  - internal/lane/lane_e2e_test.go
  - internal/lane/lane_test.go
  - skills/auth-refresh/references/workflow.md
---

# Plan: Ambiguous match guard for clicktext and selector actions

Stop `clicktext` and selector-based lane actions from silently acting on the first of several matching elements by failing with the match count and a short sample of matched elements unless the caller specifies `index`, and add an `exact` matching option to `clicktext`.

## Context

### Owner summary

Every selector action in `internal/lane/server.go` (`click`, `fill`, `fillcred`, `select`, `html`) calls `p.Locator(c.Selector).First()`, and `clicktext` calls `p.GetByText(c.Text).First()` with substring matching. When a selector or text matches more than one element, the lane acts on the first match and reports `ok: true`. On the previous JS driver, a substring `clicktext` matched the wrong button and created an unintended environment.

This feature adds an optional `index` field (zero-based integer) to `Command` and a shared locator resolution helper in `internal/lane/server.go`. When `index` is omitted and the locator matches more than one element, the action refuses to run and returns an error containing the match count and up to 5 short element summaries, plus `matches` and `samples` in the JSON result. Password input values are masked as `(filled)` in samples so secrets are never echoed. When `index` is supplied (for example `"index": 0`), the action targets `loc.Nth(index)` directly; negative indices are rejected immediately. `fillcred` validates its lane section and field name before resolving the locator so cross-lane credential attempts still fail with `LANE MISMATCH`.

`clicktext` also gains an optional boolean `exact` field passed to Playwright's `GetByText`, defaulting to `true` (whole-text match after Playwright whitespace normalization; callers pass `"exact": false` when substring matching is wanted).

No checks have been run yet for this change. Validation is planned through unit tests in `internal/lane/lane_test.go` and real-browser end-to-end tests in `internal/lane/lane_e2e_test.go` covering ambiguous `clicktext`, exact vs substring `clicktext`, ambiguous selector actions with and without `index`, negative `index`, and password sample masking. This revision folds the owner's Q1 decision (`exact: true` default) and awaits scoped independent spec review R-3 and acceptance. Acceptance authorizes task breakdown and implementation on a feature branch; shipping, merging, and releasing remain separate approvals.

### Background

**Harm statement:** When an agent sends `clicktext` or a selector action (`click`, `fill`, `fillcred`, `select`, `html`) that matches multiple elements, the lane silently targets the first element and returns `"ok": true`. A wrong click on a web UI (such as creating an environment, deleting a resource, or approving the wrong prompt) causes real side effects that do not heal on their own. The simplest alternative without driver changes would be telling agents in `workflow.md` to inspect `controls` or `html` before every click and always write unique selectors. Enforcing a match-count guard in the driver beats that alternative because agents still write broad selectors or short button labels under time pressure, and a fail-closed check in the driver catches ambiguity before any click or fill fires.

Current repository state observed on `main`:
- `internal/lane/lane.go:15-29`: `Command` has `Selector` and `Text`, with no `Index` or `Exact` field.
- `internal/lane/server.go:466`: `first := func() playwright.Locator { return p.Locator(c.Selector).First() }` is used by `click` (line 472), `fill` (line 476), `fillcred` (line 478), `select` (line 486), and `html` (line 527).
- `internal/lane/server.go:473-474`: `clicktext` calls `p.GetByText(c.Text).First().Click(...)` with no `PageGetByTextOptions` (Playwright defaults `Exact` to `false`, case-insensitive substring match).
- `internal/lane/server.go:448-451`: `server.do` truncates `res.Error` to 300 bytes, so structured extra fields (`matches`, `samples`) are needed alongside a concise error message when ambiguity occurs.
- `internal/lane/lane_e2e_test.go:182-187`: tests cross-lane credential refusal using `Command{Action: "fillcred", Selector: "input", Field: "user", Section: "other"}` on `/login`, which has four `<input>` elements.
- `skills/auth-refresh/references/workflow.md:76-79`: lists `click {selector}`, `clicktext {text}`, `fill {selector,text}`, `fillcred {selector,field}`, `select`, and `html {selector}`.

## Scope

In scope:
- Add `Index *int` (`json:"index,omitempty"`) and `Exact *bool` (`json:"exact,omitempty"`) to `Command` in `internal/lane/lane.go`.
- Add a shared locator resolver in `internal/lane/server.go` used by `click`, `clicktext`, `fill`, `fillcred`, `select`, and `html`.
- Fail closed when `index` is omitted and the locator matches more than one element, returning a clear error plus `matches` (int) and `samples` (up to 5 short element descriptions) in `Result.Extra`.
- Mask password input values as `(filled)` in sample descriptions so ambiguity errors never leak secrets.
- Support `index` (zero-based) to disambiguate intentional multi-match targeting, rejecting negative indices.
- Support `exact` on `clicktext`, defaulting to `true` (whole-text match; pass `"exact": false` for substring matching).
- Validate `fillcred` lane section and field before locator resolution so `LANE MISMATCH` takes precedence over ambiguous selectors.
- Update `skills/auth-refresh/references/workflow.md` to document `index`, `exact`, and the ambiguous-match error behavior.
- Add unit tests in `internal/lane/lane_test.go` and end-to-end browser tests in `internal/lane/lane_e2e_test.go`.

Out of scope:
- Changing Playwright's default `actionTimeout` (15000ms) or wait strategy for missing elements (`count == 0` still delegates to Playwright's auto-wait until timeout).
- Adding CSS/XPath selector rewriting or fuzzy matching.
- Adding new lane actions (covered separately by [michielvha/auth-refresh#18](https://github.com/michielvha/auth-refresh/issues/18)).

## Design

### Command schema (`internal/lane/lane.go`)

Add two pointer fields to `Command`:
- `Index *int` with tag `json:"index,omitempty"` (pointer rather than `int` so `"index": 0` is distinguishable from omitted `nil`).
- `Exact *bool` with tag `json:"exact,omitempty"` (pointer rather than `bool` so omitted defaults to `true` while explicit `false` opts into substring matching).

### Locator resolution (`internal/lane/server.go`)

Replace `first()` with a helper `resolveLocator(loc playwright.Locator, index *int, out map[string]any) (playwright.Locator, error)`:
1. If `index != nil`:
   - If `*index < 0`, return `fmt.Errorf("index must be >= 0, got %d", *index)`.
   - Return `loc.Nth(*index), nil`. (If `*index` is out of range for currently matched elements, Playwright's action waits up to `actionTimeout` and fails with a timeout rather than acting on the wrong element.)
2. If `index == nil`:
   - Call `n, err := loc.Count()`. If `err != nil`, return `nil, fmt.Errorf("counting matches: %w", err)`.
   - If `n > 1`:
     - Collect up to 5 short sample descriptions via a single non-waiting `loc.EvaluateAll` JS call that slices `els.slice(0, 5)` in the browser (avoiding Playwright's 30s default per-element `Evaluate` wait under `s.mu` if an element disappears between `Count()` and sampling). For `<input type="password">` use `tag/type/name/id` with `(filled)` if non-empty (never `el.value`); for other elements use trimmed `(el.innerText || el.value || el.placeholder || el.getAttribute('aria-label') || '').trim().slice(0, 60)`, falling back to `tag#id` or `tag[name=...]` or `tag`. If `EvaluateAll` returns an error (for example during a navigation), fall back to an empty `samples` slice so ambiguity still fails fast and closed.
     - Set `out["matches"] = n` and `out["samples"] = samples`.
     - Return `nil, fmt.Errorf("ambiguous match: %d elements matched (pass index 0..%d or narrow selector): %s", n, n-1, strings.Join(samples, " | "))`.
   - If `n <= 1`:
     - Return `loc, nil` (not `loc.First()`). Using `loc` directly preserves Playwright's auto-wait when `n == 0` (the element has not rendered yet) and relies on Playwright strict mode to fail if multiple elements appear while waiting, instead of silently picking the first one.

### Action wiring (`internal/lane/server.go`)

- `click`: resolve `p.Locator(c.Selector)`, then `.Click(...)`.
- `clicktext`: default `exact` to `true` (`exact := c.Exact == nil || *c.Exact`), build `p.GetByText(c.Text, playwright.PageGetByTextOptions{Exact: playwright.Bool(exact)})`, resolve with `resolveLocator`, then `.Click(...)`.
- `fill`: resolve `p.Locator(c.Selector)`, then `.Fill(...)`.
- `fillcred`: move lane-section and field validation (`LANE MISMATCH`, `field must be user or pass`) before calling `resolveLocator(p.Locator(c.Selector), c.Index, out)`, then look up credential and `.Fill(...)`. This preserves the existing cross-lane test at `internal/lane/lane_e2e_test.go:182-187`.
- `select`: resolve `p.Locator(c.Selector)`, then `.SelectOption(...)`.
- `html`: resolve `p.Locator(c.Selector)`, then `.InnerHTML(...)`.

Note on `server.do` error truncation (`internal/lane/server.go:448-451`): keep the 300-byte cap on `res.Error`; callers and agents can inspect `matches` and `samples` in the top-level JSON reply even if the error string is trimmed.

### Failure, concurrency, and compatibility behavior

- **Concurrent requests:** All actions run under `s.mu` (`internal/lane/server.go:428-430`), so `Count()` and the subsequent Playwright action do not interleave with another lane command.
- **Race with dynamic DOM changes:** Between `Count()` returning `1` (or `0`) and the action executing, the page DOM could insert a second matching element. Returning `loc` without `.First()` ensures Playwright strict mode rejects the action rather than silently clicking the first match.
- **Partial failure / retry:** When an ambiguous match error is returned, no click, fill, or select has been sent to the page. The caller can safely retry with a narrower selector, `"exact": true`, or `"index": <n>`.
- **Upgrade / rollback:** Adding optional `index` and `exact` fields is additive. Any existing caller that previously relied on `.First()` silently picking the first of multiple matches will now receive an explicit error until it narrows its selector or passes `"index": 0`. Checking existing workflow commands in `skills/auth-refresh/references/workflow.md`: `a[data-se=button] >> nth=1` (line 279) already resolves to 1 element; `#idSIButton9`, `input[name=otc]`, `input[name=identifier]`, `input[type=password]`, and `input[type=submit]` target single elements on standard login forms.

### Release path

This change modifies the Go binary (`internal/lane/lane.go`, `internal/lane/server.go`) and skill documentation (`skills/auth-refresh/references/workflow.md`). Merging to `main` runs `.github/workflows/ci.yml` (`verify` and `browser-e2e`), then `version` and `.github/workflows/release.yml` to publish signed archives and update `auth-refresh.lock.json` and plugin manifests.

## Acceptance Criteria

- [x] AC-01: When a selector matches more than one element and `index` is omitted, `click`, `fill`, `fillcred` (for a valid lane/field), `select`, and `html` fail without acting on the page and return `matches` equal to the match count and `samples` containing up to 5 element summaries.
      Evidence: `TestCommandIndexExactJSON` locally and GitHub Actions `browser-e2e` run `46803623064` job `143196020510` (`f4b6fd5`), `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` passed; confirmed in R-5.
- [x] AC-02: When `index` is provided (including `0`), selector actions and `clicktext` act on the zero-based `Nth(index)` matching element; a negative `index` fails with a validation error without acting on the page.
      Evidence: `TestCommandIndexExactJSON` locally and GitHub Actions `browser-e2e` run `46803623064` job `143196020510` (`f4b6fd5`), `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` passed; confirmed in R-5.
- [x] AC-03: `clicktext` defaults to exact text matching (`exact: true`) and supports `"exact": false` for substring matching; when two elements match (for example, two buttons sharing a substring under `exact: false`), `clicktext` fails without clicking and returns `matches` and `samples`, while default exact matching or `index` clicks the intended button only.
      Evidence: `TestCommandIndexExactJSON` locally and GitHub Actions `browser-e2e` run `46803623064` job `143196020510` (`f4b6fd5`), `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` passed; confirmed in R-5.
- [x] AC-04: When an ambiguous selector matches password inputs, `samples` never includes any password value (showing `(filled)` instead), and a cross-lane `fillcred` request still fails with `LANE MISMATCH`.
      Evidence: GitHub Actions `browser-e2e` run `46803623064` job `143196020510` (`f4b6fd5`), `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` and `cross-lane_credentials_are_refused` passed; confirmed in R-5.
- [x] AC-05: `skills/auth-refresh/references/workflow.md` documents `index`, `exact` (default `true`, `"exact": false` for substring matching), and the ambiguous-match refusal behavior.
      Evidence: inspected `skills/auth-refresh/references/workflow.md:77-80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'` (8 tests OK).

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01, AC-02 | Unit test in `internal/lane/lane_test.go` verifies `Command` JSON round-trip for `index: 0`, omitted `index`, and `exact: true/false`; E2E subtests in `internal/lane/lane_e2e_test.go` (`AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`) test ambiguity refusal without `index` (asserting `matches` and `samples`, and no page mutation) across all five selector actions (`click`, `fill`, valid-lane `fillcred`, `select`, and `html`), disambiguation via `index: 0` and `index: 1`, negative `index: -1` refusal, and a `> 5` element match (for example 7 matching buttons) asserting `matches: 7` and `len(samples) == 5`. |
| AC-03 | E2E subtest in `internal/lane/lane_e2e_test.go` loads a page with two buttons whose labels share a substring (for example `Save` and `Save and continue`), verifying `exact: false` without `index` fails with `matches: 2` and clicks neither button, `exact: false` with `index: 1` clicks only `Save and continue`, and omitted `exact` (default `true`) clicks only `Save`. |
| AC-04 | E2E subtest in `internal/lane/lane_e2e_test.go` fills a password input, triggers an ambiguous selector matching two password inputs, and asserts `samples` does not contain the password and contains `(filled)`; existing `cross-lane credentials are refused` subtest continues to pass with `LANE MISMATCH`. |
| AC-05 | Inspect `skills/auth-refresh/references/workflow.md` driver action notes for `index`, `exact`, and ambiguous-match errors; run `python3 -m unittest discover -s scripts -p 'test_*.py'`. |

## Tasks

- [x] T1 `internal/lane/lane_test.go`, `internal/lane/lane_e2e_test.go` - add failing unit tests for `Command` JSON round-trip of `index: 0`, omitted `index`, and `exact: true/false`, plus E2E subtests covering ambiguity refusal across `click`, `fill`, valid-lane `fillcred`, `select`, and `html`, disambiguation via `index`, negative `index: -1` refusal, >5 match sample cap (7 buttons -> `len(samples) == 5`), `clicktext` default `exact: true` vs `exact: false` with and without `index`, and password sample masking; `TMPDIR=/tmp go test -count=1 ./internal/lane/...` fails because `Index` and `Exact` fields do not exist yet (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./internal/lane/...` failed to build (`unknown field Index/Exact in struct literal of type Command`, `c.Index undefined`, `c.Exact undefined`).
- [x] T2 `internal/lane/lane.go`, `internal/lane/server.go` - add `Index *int` and `Exact *bool` to `Command`, implement `resolveLocator` with `EvaluateAll` sampling and password masking, wire all five selector actions and `clicktext` (default `exact: true`), and validate `fillcred` lane/field before locator resolution; `TMPDIR=/tmp go test -count=1 ./...`, `go vet ./...`, and `golangci-lint run` pass (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./...` (including all 4 `TestCommandIndexExactJSON` subtests), `go vet ./...`, and `golangci-lint run` (0 issues) passed; `TestLaneEndToEnd` skipped locally on macOS arm64 pending Linux `browser-e2e` CI.
- [x] T3 `skills/auth-refresh/references/workflow.md` - document `index`, `exact` (default `true`, `"exact": false` for substring matching), and ambiguous-match refusal behavior; `python3 -m unittest discover -s scripts -p 'test_*.py'` passes (AC-05)
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'` passed (Ran 8 tests OK).

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-01 | R-1 | spec | `f74a71a` | unknown | procedural | 2 should-fix findings (0 blocking); revising before acceptance |
| 2026-12-01 | R-2 | spec | `39fa66a` | unknown | procedural | clean (NO FINDINGS) |
| 2026-12-01 | R-3 | spec | `edf3232` | unknown | procedural | clean (0 blocking, 0 should-fix, 1 unapplied nit) |
| 2026-12-02 | R-3 | spec | `edf3232` | n/a | n/a | accepted by owner |
| 2026-12-02 | R-4 | implementation | `8028564` | unknown | procedural | AC-05 met; AC-01 to AC-04 not verified locally (Linux browser-e2e pending) |
| 2026-12-02 | R-5 | implementation | `f4b6fd5` | unknown | procedural | all criteria met (verified locally + Linux browser-e2e CI run 46803623064) |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Test Plan
EVIDENCE: docs/internal/plans/lane-ambiguous-match-guard.md:107-109 requires ambiguity refusal across click, fill, fillcred (valid lane/field), select, and html with up to 5 samples (AC-01) and requires clicktext with index to click Nth(index) (AC-02, AC-03). The Test Plan rows at lines 117-118 only cover a selector matching two buttons and two inputs, omitting select, html, valid-lane fillcred, clicktext with index, and a >5 match case for the 5-sample cap.
PROPOSAL: Expand the AC-01, AC-02 and AC-03 Test Plan rows to cover select, html, valid-lane fillcred, clicktext with index, and a >5 element match asserting len(samples) == 5 so a partial implementation cannot pass the proof.

FINDING: F-02
KIND: judgement
SEVERITY: should-fix
WHERE: Design
EVIDENCE: docs/internal/plans/lane-ambiguous-match-guard.md:77 specifies collecting samples by evaluating JS on each of the first min(n, 5) matched elements without specifying EvaluateAll, a timeout, or error handling. In github.com/mxschmitt/playwright-go v0.6201.1, Locator.Evaluate defaults to a 30000ms timeout (LocatorEvaluateOptions.Timeout), so if the DOM removes a matched element between loc.Count() and loc.Nth(i).Evaluate(), sequential evaluation can block under s.mu for 30s per missing element (up to 150s) or mask the ambiguity error.
PROPOSAL: Use a single non-waiting loc.EvaluateAll call that slices the first 5 elements in JavaScript, or bound per-element Evaluate with a short timeout and fall back to partial samples on error so ambiguity still fails fast and closed.

### R-2

NO FINDINGS

### R-3

FINDING: F-01
KIND: factual
SEVERITY: nit
WHERE: Design (Failure, concurrency, and compatibility behavior)
EVIDENCE: This revision folded Q1 so clicktext defaults to exact: true (docs/internal/plans/lane-ambiguous-match-guard.md:26, 50, 66, 86, 109), changing the default from Playwright's substring match (exact: false) to exact whole-text matching. docs/internal/plans/lane-ambiguous-match-guard.md:99 still states that adding optional index and exact fields is additive and only notes the .First() breaking change, without noting that callers passing partial text to clicktext without "exact": false will stop matching. Line 98 also lists retrying with "exact": true even though exact: true is now the default.
PROPOSAL: Note in Upgrade / rollback that changing clicktext to default exact: true breaks existing callers relying on substring matching until they pass "exact": false, and note in Partial failure / retry that exact: true is already the default when exact is omitted.

### R-4

CRITERION: AC-01 When a selector matches more than one element and `index` is omitted, `click`, `fill`, `fillcred` (for a valid lane/field), `select`, and `html` fail without acting on the page and return `matches` equal to the match count and `samples` containing up to 5 element summaries.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...`, `8028564b0282126d9ff38bd688136f423918f821`, unit tests passed (`TestCommandIndexExactJSON` 4/4) and `go vet ./...` plus `golangci-lint run` passed with 0 issues, but `TestLaneEndToEnd` was skipped because playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js` missing). Browser execution of the ambiguity checks in `internal/lane/lane_e2e_test.go:277-365` was not observed.

CRITERION: AC-02 When `index` is provided (including `0`), selector actions and `clicktext` act on the zero-based `Nth(index)` matching element; a negative `index` fails with a validation error without acting on the page.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...`, `8028564b0282126d9ff38bd688136f423918f821`, `TestCommandIndexExactJSON` passed for omitted `index` and `index: 0`, but `TestLaneEndToEnd` was skipped because playwright driver 1.62.1 is not installed locally. Browser execution of `index: 0`, `index: 1`, and negative `index: -1` in `internal/lane/lane_e2e_test.go:303-351` was not observed.

CRITERION: AC-03 `clicktext` defaults to exact text matching (`exact: true`) and supports `"exact": false` for substring matching; when two elements match (for example, two buttons sharing a substring under `exact: false`), `clicktext` fails without clicking and returns `matches` and `samples`, while default exact matching or `index` clicks the intended button only.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...`, `8028564b0282126d9ff38bd688136f423918f821`, `TestCommandIndexExactJSON` passed for `exact: true`, `exact: false`, and omitted `exact`, but `TestLaneEndToEnd` was skipped because playwright driver 1.62.1 is not installed locally. Browser execution of the `clicktext` exact and substring subtests in `internal/lane/lane_e2e_test.go:328-350` was not observed.

CRITERION: AC-04 When an ambiguous selector matches password inputs, `samples` never includes any password value (showing `(filled)` instead), and a cross-lane `fillcred` request still fails with `LANE MISMATCH`.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...`, `8028564b0282126d9ff38bd688136f423918f821`, code inspection of `internal/lane/server.go:612-647` shows password masking and pre-resolution lane validation, but `TestLaneEndToEnd` was skipped because playwright driver 1.62.1 is not installed locally. Browser execution of password sample masking (`internal/lane/lane_e2e_test.go:352-363`) and cross-lane `fillcred` refusal (`internal/lane/lane_e2e_test.go:183-188`) was not observed.

CRITERION: AC-05 `skills/auth-refresh/references/workflow.md` documents `index`, `exact` (default `true`, `"exact": false` for substring matching), and the ambiguous-match refusal behavior.
VERDICT: met
EVIDENCE: Inspected `skills/auth-refresh/references/workflow.md:76-80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'`, `8028564b0282126d9ff38bd688136f423918f821`, workflow documentation states `clicktext {text,exact}`, default `"exact": true`, `"exact": false` for substring matching, zero-based `"index"`, and ambiguous-match refusal returning `matches` and up to 5 `samples`, and all 8 Python script tests passed. No limitations.

### R-5

CRITERION: AC-01 When a selector matches more than one element and `index` is omitted, `click`, `fill`, `fillcred` (for a valid lane/field), `select`, and `html` fail without acting on the page and return `matches` equal to the match count and `samples` containing up to 5 element summaries.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...`, `go vet ./...`, `golangci-lint run`, and `gh run view 46803623064 --repo michielvha/auth-refresh --job 143196020510 --log`, `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`, local unit tests (`TestCommandIndexExactJSON` 4/4), `go vet`, and `golangci-lint` (0 issues) passed, and Linux `browser-e2e` CI job `143196020510` (verified `headSha` `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`) passed `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` (0.14s) verifying ambiguity refusal across `click`, `fill`, valid-lane `fillcred`, `select`, and `html`, no page mutation, and the 5-sample cap on 7 matches (`matches: 7`, `len(samples) == 5`). No limitations.

CRITERION: AC-02 When `index` is provided (including `0`), selector actions and `clicktext` act on the zero-based `Nth(index)` matching element; a negative `index` fails with a validation error without acting on the page.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `gh run view 46803623064 --repo michielvha/auth-refresh --job 143196020510 --log`, `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`, local `TestCommandIndexExactJSON` (`omitted`, `index_zero`) passed, and Linux `browser-e2e` CI job `143196020510` (verified `headSha` `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`) passed `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` verifying `html` with `index: 0` and `index: 1`, `clicktext` with `index: 1`, and negative `index: -1` refusal without page mutation. No limitations.

CRITERION: AC-03 `clicktext` defaults to exact text matching (`exact: true`) and supports `"exact": false` for substring matching; when two elements match (for example, two buttons sharing a substring under `exact: false`), `clicktext` fails without clicking and returns `matches` and `samples`, while default exact matching or `index` clicks the intended button only.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `gh run view 46803623064 --repo michielvha/auth-refresh --job 143196020510 --log`, `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`, local `TestCommandIndexExactJSON` (`omitted`, `exact_true`, `exact_false`) passed, and Linux `browser-e2e` CI job `143196020510` (verified `headSha` `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`) passed `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` verifying substring `exact: false` fails with `matches: 2` and clicks neither button, `exact: false` with `index: 1` clicks only `Save and continue`, and omitted `exact` (default `true`) clicks only `Save`. No limitations.

CRITERION: AC-04 When an ambiguous selector matches password inputs, `samples` never includes any password value (showing `(filled)` instead), and a cross-lane `fillcred` request still fails with `LANE MISMATCH`.
VERDICT: met
EVIDENCE: Inspected `internal/lane/server.go:612-647` and `gh run view 46803623064 --repo michielvha/auth-refresh --job 143196020510 --log`, `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`, Linux `browser-e2e` CI job `143196020510` (verified `headSha` `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`) passed `TestLaneEndToEnd/ambiguous_selector_and_clicktext_actions_fail_closed_unless_disambiguated` (confirming ambiguous `.dup-pw` samples exclude `hunter2` and show `(filled)`) and `TestLaneEndToEnd/cross-lane_credentials_are_refused` (0.00s, confirming cross-lane `fillcred` fails with `LANE MISMATCH`). No limitations.

CRITERION: AC-05 `skills/auth-refresh/references/workflow.md` documents `index`, `exact` (default `true`, `"exact": false` for substring matching), and the ambiguous-match refusal behavior.
VERDICT: met
EVIDENCE: Inspected `skills/auth-refresh/references/workflow.md:76-80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'`, `f4b6fd589bfdf8a79bed49956aacc86f1e991ad3`, workflow documentation states `clicktext {text,exact}`, default `"exact": true`, `"exact": false` for substring matching, zero-based `"index"`, and ambiguous-match refusal returning `matches` and up to 5 `samples`, and all 8 Python script tests passed (0.512s). No limitations.

## Sources

- [michielvha/auth-refresh#17](https://github.com/michielvha/auth-refresh/issues/17): Problem report, incident where substring `clicktext` created a stray environment, and proposal for match counting, `index`, and `exact`.
