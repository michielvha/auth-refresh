---
status: complete
status_description: "All criteria met in R-4 (b8819ef) including Linux browser-e2e CI run 46803623263; PR #28 ready for merge."
branch: fix/lane-output-truncation-flags
issue: https://github.com/michielvha/auth-refresh/issues/16
goal: "Lane text, html, and controls actions report truncation explicitly with truncated: true and full length whenever they cut output."
covers:
  - internal/lane/server.go
  - internal/lane/lane_e2e_test.go
  - internal/lane/lane_test.go
  - skills/auth-refresh/references/workflow.md
---

# Plan: Explicit truncation flags on text, html, and controls lane actions

Make the `text`, `html`, and `controls` lane actions signal whenever they cut output by setting `truncated: true` and reporting the full length as `len`, and update the workflow instructions so agents switch to `textfull` or a narrower `html` selector when they see the flag.

## Context

### Owner summary

The `text`, `html`, and `controls` actions in `internal/lane/server.go` silently slice long output at 3000 bytes (`text`), 6000 bytes (`html`), and 70 characters per control (`controls`). When a page is long or holds a long value such as a freshly minted token, the agent receives an apparently complete response with the needed content missing and wastes debugging turns before realizing the output was cut.

This feature keeps the existing output caps so normal responses stay compact, and adds explicit truncation metadata whenever output is cut:
- `text`: when full page text exceeds 3000 bytes, slices safely on a UTF-8 boundary within 3000 bytes and sets top-level `truncated: true` and `len: <full byte length>`.
- `html`: when inner HTML exceeds 6000 bytes, slices safely on a UTF-8 boundary within 6000 bytes and sets top-level `truncated: true` and `len: <full byte length>`.
- `controls`: for each non-secret visible control whose trimmed text exceeds 70 characters, sets `truncated: true` and `len: <full character length>` on that control object and sets top-level `truncated: true` on the action result. Password inputs (`type === "password"`) continue to report `(filled)` or `""` and never set `truncated` or `len`, so password length is never leaked.

When output fits within the limit, `truncated` and `len` are omitted so existing untruncated responses keep their exact shape. `skills/auth-refresh/references/workflow.md` is updated to document the flag and direct agents to use `textfull` or a narrower `html` selector when `truncated: true` appears.

No checks have been run yet for this change. Validation is planned through unit tests in `internal/lane/lane_test.go` and real-browser end-to-end tests in `internal/lane/lane_e2e_test.go` covering inputs both below and above each action's limit plus password masking. Independent spec review R-2 at `39fa66a` returned no findings (model identity unattested); this spec is awaiting owner acceptance. Acceptance authorizes task breakdown and implementation on a feature branch; shipping, merging, and releasing remain separate approvals.

### Background

**Harm statement:** Agents driving browser lanes rely on `text`, `html`, and `controls` to inspect page state and read generated values. Silent truncation hides tokens or lower-page content without any signal, causing false diagnoses (such as treating a populated page as empty) and wasted debugging rounds. The problem recurs on any long page and does not heal on its own. The simplest alternative without changing the driver would be instructing agents in `workflow.md` to always call `textfull` and inspect files on disk, or to guess when output looks short. Adding `truncated` and `len` flags in the driver beats that alternative because small pages stay inline in one JSON reply, while long pages signal truncation deterministically without extra file reads.

Current repository state observed on `main`:
- `internal/lane/server.go:508-514`: `text` calls `bodyText(p)` and runs `if len(t) > 3000 { t = t[:3000] }` without setting any truncation field.
- `internal/lane/server.go:515-525`: `textfull` writes the full text to a file via `SafeOutFile` and returns `saved` and `len: len(t)` (byte length).
- `internal/lane/server.go:526-532`: `html` calls `first().InnerHTML(...)` and runs `if len(h) > 6000 { h = h[:6000] }` without setting any truncation field.
- `internal/lane/server.go:533-536` and `650-658`: `controls` evaluates `controlsJS`, which slices each non-password control's trimmed text with `.slice(0, 70)` and returns an array of control objects without recording whether any entry was cut.
- `skills/auth-refresh/references/workflow.md:76-79`: lists `text`, `textfull {file}`, `html {selector}`, and `controls`, with no mention of output limits or truncation flags.

## Scope

In scope:
- Add a UTF-8-safe truncation helper in `internal/lane/server.go` for `text` (limit 3000 bytes) and `html` (limit 6000 bytes) that sets `out["truncated"] = true` and `out["len"] = len(full)` when truncated, and omits both fields when not truncated or when an error occurs.
- Update `controlsJS` and the `controls` handler in `internal/lane/server.go` so each truncated non-secret control includes `truncated: true` and `len: <full JS string length>`, and the `controls` result includes top-level `truncated: true` whenever at least one returned control was truncated.
- Ensure password inputs (`el.type === 'password'`) never emit `truncated` or `len` regardless of password length.
- Update `skills/auth-refresh/references/workflow.md` to explain `truncated: true` / `len` and instruct the agent to switch to `textfull` or a narrower `html` selector when it sees `truncated: true`.
- Add unit tests for the truncation helper in `internal/lane/lane_test.go` and end-to-end browser tests in `internal/lane/lane_e2e_test.go` for `text`, `html`, and `controls` (truncated, untruncated, and long password input).

Out of scope:
- Changing the existing cap sizes (3000 for `text`, 6000 for `html`, 70 for `controls`).
- Adding pagination, offset, or custom limit parameters to `text`, `html`, or `controls`.
- Adding truncation flags to `textfull` (it writes the full text to disk and already reports `len`).

## Design

### Truncation helper for `text` and `html` (`internal/lane/server.go`)

Add a small helper `truncateUTF8(s string, maxBytes int) (out string, fullLen int, truncated bool)` in `internal/lane/server.go`:
- If `len(s) <= maxBytes`, return `(s, len(s), false)`.
- Otherwise, find the largest index `<= maxBytes` that lies on a UTF-8 rune boundary (avoiding splitting a multi-byte character in the middle, which `encoding/json` would turn into replacement characters), and return `(s[:cut], len(s), true)`.
- Recording `fullLen = len(s)` matches `textfull`'s existing `out["len"] = len(t)` at `internal/lane/server.go:524` (one-line reason for bytes over runes: consistent with `textfull` and existing byte caps).

In `server.act`:
- `case "text"`: call `bodyText(p)`. If `err != nil`, return `err` without setting `truncated` or `len`. Otherwise call `truncateUTF8(t, 3000)`. Set `out["text"] = clipped`. If `truncated`, set `out["truncated"] = true` and `out["len"] = fullLen`.
- `case "html"`: call `first().InnerHTML(...)`. If `err != nil`, return `err` without setting `truncated` or `len`. Otherwise call `truncateUTF8(h, 6000)`. Set `out["html"] = clipped`. If `truncated`, set `out["truncated"] = true` and `out["len"] = fullLen`.

### `controls` truncation (`internal/lane/server.go`)

Update `controlsJS` (`internal/lane/server.go:650-658`):
- For each element matching `input,button,a,[role=button],select,textarea`:
  - Keep `const isSecret = el.type === 'password'`.
  - Compute `const raw = isSecret ? '' : (el.innerText || el.value || el.placeholder || '').trim()`.
  - Keep `text`: if `isSecret`, `el.value ? '(filled)' : ''`; else `raw.slice(0, 70)`.
  - If `!isSecret && raw.length > 70`, attach `truncated: true` and `len: raw.length` to the control object. Do not attach `truncated` or `len` when `isSecret` is true or `raw.length <= 70`.
- Filter visible controls with `f.visible && (f.text || f.name || f.id)` as before.
- Return `{controls: list, truncated: list.some(f => f.truncated === true)}` from `controlsJS` (or inspect the returned slice in Go). Returning an object `{controls, truncated}` from `controlsJS` avoids re-walking `[]any` in Go; in `case "controls"`, if `err != nil` return `err`, otherwise extract `controls` into `out["controls"]` and, when `truncated` is true, set `out["truncated"] = true`. Top-level `len` is omitted for `controls` because each control has its own text length, carried on the truncated entry itself.

### Workflow instructions (`skills/auth-refresh/references/workflow.md`)

Beside the driver actions list (`skills/auth-refresh/references/workflow.md:76-79`), document that `text`, `html`, and `controls` add `"truncated":true` (and `"len"` for the full length) when output is cut, and instruct the agent to switch to `textfull` (for `text`) or a narrower `html` selector (for `html` or a truncated `controls` entry) whenever `truncated: true` appears.

### Failure, concurrency, and compatibility behavior

- **Concurrent requests:** `text`, `html`, and `controls` are read-only actions serialized by `s.mu` in `server.cmd` (`internal/lane/server.go:428-430`).
- **Partial failure:** If `bodyText`, `InnerHTML`, or `Evaluate` returns an error, `act` returns that error and does not emit misleading `truncated` or `len` metadata.
- **Retry / replay:** All three actions are idempotent reads; repeating a call after seeing `truncated: true` with `textfull` or a narrower `html` selector has no side effects.
- **Upgrade / rollback:** Adding optional fields `truncated` and `len` only when output is cut is additive and backwards compatible with existing callers that ignore unknown JSON keys. Rolling back removes the optional fields without affecting saved lane state.

### Release path

This change modifies the Go binary (`internal/lane/server.go`) and skill workflow documentation (`skills/auth-refresh/references/workflow.md`). Merging to `main` triggers `.github/workflows/ci.yml` (`verify` and `browser-e2e`), then `version` and `.github/workflows/release.yml`, which builds signed release archives and pins `auth-refresh.lock.json` and plugin manifests.

## Acceptance Criteria

- [x] AC-01: When page text exceeds 3000 bytes, `text` returns output capped within 3000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when page text is 3000 bytes or shorter, `truncated` and `len` are absent.
      Evidence: `TestTruncateUTF8` (5/5) locally and GitHub Actions `browser-e2e` run `46803623263` job `143196021235` (`b8819ef`), `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed; confirmed in R-4.
- [x] AC-02: When an element's inner HTML exceeds 6000 bytes, `html` returns output capped within 6000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when inner HTML is 6000 bytes or shorter, `truncated` and `len` are absent.
      Evidence: `TestTruncateUTF8` (5/5) locally and GitHub Actions `browser-e2e` run `46803623263` job `143196021235` (`b8819ef`), `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed; confirmed in R-4.
- [x] AC-03: When any visible non-password control's trimmed text exceeds 70 characters, `controls` returns that entry with `text` capped at 70 characters, `truncated: true`, and `len` equal to its full text length, and sets top-level `truncated: true`; when no returned control exceeds 70 characters, both `truncated` and `len` are absent from entries and `truncated` is absent from top-level output.
      Evidence: GitHub Actions `browser-e2e` run `46803623263` job `143196021235` (`b8819ef`), `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed for both `/controls-short-pass` and `/controls-long`; confirmed in R-4.
- [x] AC-04: A visible password input whose value exceeds 70 characters reports `text: "(filled)"` and omits both `truncated` and `len`, and does not trigger top-level `truncated: true`.
      Evidence: GitHub Actions `browser-e2e` run `46803623263` job `143196021235` (`b8819ef`), `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed for `/controls-short-pass` with 90-char password; confirmed in R-4.
- [x] AC-05: `skills/auth-refresh/references/workflow.md` documents the `truncated` and `len` fields and instructs the agent to switch to `textfull` or a narrower `html` selector when `truncated: true` is returned.
      Evidence: inspected `skills/auth-refresh/references/workflow.md:80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'` (8 tests OK).

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01, AC-02 | Unit tests in `internal/lane/lane_test.go` (`TMPDIR=/tmp go test ./internal/lane/...`) verify `truncateUTF8` on short, exact-limit, over-limit ASCII, and over-limit multi-byte UTF-8 strings; E2E subtests in `internal/lane/lane_e2e_test.go` (`AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`) verify `text` (>3000 bytes and <=3000 bytes) and `html` (>6000 bytes and <=6000 bytes). |
| AC-03, AC-04 | E2E subtests in `internal/lane/lane_e2e_test.go` (`AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`) run two separate page checks: (1) a page with only short non-password controls (`<= 70` chars) and a password input filled with `> 70` characters, asserting top-level `truncated` is absent, no entry has `truncated` or `len`, the password entry shows `(filled)`, and the password value is absent; and (2) a page with a `> 70`-character non-password control and a short control, asserting per-entry `truncated: true` and `len` on the long control, absence of `truncated` and `len` on the short control, and top-level `truncated: true`. |
| AC-05 | Inspect `skills/auth-refresh/references/workflow.md` driver action documentation for `truncated`, `len`, `textfull`, and narrower `html` selector guidance; run `python3 -m unittest discover -s scripts -p 'test_*.py'` to verify workflow script tests still pass. |

## Tasks

- [x] T1 `internal/lane/lane_test.go`, `internal/lane/lane_e2e_test.go` - add failing unit tests for `truncateUTF8` and browser e2e subtests for `text`, `html`, and `controls` truncation (including separate untruncated+long-password and truncated-control pages); `TMPDIR=/tmp go test -count=1 ./internal/lane/...` fails because `truncateUTF8` does not exist yet (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./internal/lane/...` failed to build with `internal/lane/lane_test.go:172:24: undefined: truncateUTF8`.
- [x] T2 `internal/lane/server.go` - implement `truncateUTF8`, emit `truncated: true` and `len` on cut `text`/`html` outputs, and update `controlsJS` and the `controls` handler to emit per-entry `truncated`/`len` and top-level `truncated` while keeping password inputs masked without `truncated`/`len`; `TMPDIR=/tmp go test -count=1 ./...`, `go vet ./...`, and `golangci-lint run` pass (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./...` (including all 5 `TestTruncateUTF8` subtests), `go vet ./...`, and `golangci-lint run` (0 issues) passed; `TestLaneEndToEnd` skipped locally on macOS arm64 pending Linux `browser-e2e` CI.
- [x] T3 `skills/auth-refresh/references/workflow.md` - document `truncated` and `len` on `text`, `html`, and `controls` with guidance to switch to `textfull` or a narrower `html` selector; `python3 -m unittest discover -s scripts -p 'test_*.py'` passes (AC-05)
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'` passed (Ran 8 tests OK).

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-01 | R-1 | spec | `f74a71a` | unknown | procedural | 1 should-fix and 2 nit findings (0 blocking); revising before acceptance |
| 2026-12-01 | R-2 | spec | `39fa66a` | unknown | procedural | clean (NO FINDINGS) |
| 2026-12-01 | R-2 | spec | `39fa66a` | n/a | n/a | accepted by owner |
| 2026-12-01 | R-3 | implementation | `0f41383` | unknown | procedural | AC-05 met; AC-01 to AC-04 not verified locally (Linux browser-e2e pending) |
| 2026-12-02 | R-4 | implementation | `b8819ef` | unknown | procedural | all criteria met (verified locally + Linux browser-e2e CI run 46803623263) |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Test Plan
EVIDENCE: docs/internal/plans/lane-output-truncation-flags.md:109 loads one page with a short button, a button/input with >70-character text, and a password input filled with >70 characters. Because the long non-password control sets top-level `truncated: true` on that page, the test cannot verify that top-level `truncated` is absent when no returned control exceeds 70 characters (AC-03, line 100) or that a >70-character password input does not trigger top-level `truncated: true` (AC-04, line 101).
PROPOSAL: Split the `AC-03, AC-04` proof into two checks: one page with only short non-password controls and a password input filled with >70 characters (asserting top-level `truncated` is absent and no entry has `truncated` or `len`), and one page that also has a >70-character non-password control (asserting per-entry `truncated: true` and `len`, plus top-level `truncated: true`).

FINDING: F-02
KIND: factual
SEVERITY: nit
WHERE: Acceptance Criteria
EVIDENCE: docs/internal/plans/lane-output-truncation-flags.md:100 (`AC-03`) states that when no returned control exceeds 70 characters, "`truncated` is absent from entries and top-level output", omitting `len` on entries even though `Context` (`Owner summary`, line 28) and `Design` (line 77) require omitting both `truncated` and `len`.
PROPOSAL: Update `AC-03` to state that both `truncated` and `len` are absent from entries and `truncated` is absent from top-level output when no returned control exceeds 70 characters.

FINDING: F-03
KIND: factual
SEVERITY: nit
WHERE: Test Plan
EVIDENCE: docs/internal/plans/lane-output-truncation-flags.md:110 (`AC-05` row) checks `skills/auth-refresh/references/workflow.md` for "`truncated`, `textfull`, and narrower `html` selector guidance", omitting `len`, which `AC-05` (line 102) also requires.
PROPOSAL: Add `len` to the `AC-05` inspection list in the Test Plan row so the check covers every field `AC-05` requires.

### R-2

NO FINDINGS

### R-3

CRITERION: AC-01 When page text exceeds 3000 bytes, `text` returns output capped within 3000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when page text is 3000 bytes or shorter, `truncated` and `len` are absent.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, 0f41383401fb67b44005a6c2a11a5fd5ce95eb04, `TestTruncateUTF8` passed all 5 subtests (`short`, `exact_limit`, `over_limit_ascii`, `over_limit_multibyte_boundary`, `over_limit_multibyte_exact_rune`) while `TestLaneEndToEnd` skipped without `AUTH_REFRESH_E2E=1` and failed at `internal/lane/lane_e2e_test.go:140` with `AUTH_REFRESH_E2E=1` because playwright driver 1.62.1 is not installed locally, E2E browser subtest for `text` action at `internal/lane/lane_e2e_test.go:281-304` exists but its execution was not observed

CRITERION: AC-02 When an element's inner HTML exceeds 6000 bytes, `html` returns output capped within 6000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when inner HTML is 6000 bytes or shorter, `truncated` and `len` are absent.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, 0f41383401fb67b44005a6c2a11a5fd5ce95eb04, `TestTruncateUTF8` passed all 5 subtests while `TestLaneEndToEnd` failed at `internal/lane/lane_e2e_test.go:140` with `AUTH_REFRESH_E2E=1` because playwright driver 1.62.1 is not installed locally, E2E browser subtest for `html` action at `internal/lane/lane_e2e_test.go:306-327` exists but its execution was not observed

CRITERION: AC-03 When any visible non-password control's trimmed text exceeds 70 characters, `controls` returns that entry with `text` capped at 70 characters, `truncated: true`, and `len` equal to its full text length, and sets top-level `truncated: true`; when no returned control exceeds 70 characters, both `truncated` and `len` are absent from entries and `truncated` is absent from top-level output.
VERDICT: not verified
EVIDENCE: `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, 0f41383401fb67b44005a6c2a11a5fd5ce95eb04, failed at `internal/lane/lane_e2e_test.go:140` because playwright driver 1.62.1 is not installed locally, E2E browser subtests for both `/controls-short-pass` and `/controls-long` pages at `internal/lane/lane_e2e_test.go:329-398` exist but their execution was not observed

CRITERION: AC-04 A visible password input whose value exceeds 70 characters reports `text: "(filled)"` and omits both `truncated` and `len`, and does not trigger top-level `truncated: true`.
VERDICT: not verified
EVIDENCE: `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, 0f41383401fb67b44005a6c2a11a5fd5ce95eb04, failed at `internal/lane/lane_e2e_test.go:140` because playwright driver 1.62.1 is not installed locally, E2E browser subtest for `/controls-short-pass` filling a 90-character password at `internal/lane/lane_e2e_test.go:329-364` exists but its execution was not observed

CRITERION: AC-05 `skills/auth-refresh/references/workflow.md` documents the `truncated` and `len` fields and instructs the agent to switch to `textfull` or a narrower `html` selector when `truncated: true` is returned.
VERDICT: met
EVIDENCE: inspected `skills/auth-refresh/references/workflow.md:76-80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py'`, 0f41383401fb67b44005a6c2a11a5fd5ce95eb04, line 80 documents `"truncated": true` and `"len"` for `text`, `html`, and `controls` and instructs switching to `textfull` or a narrower `html` selector and all 8 workflow script tests passed (OK), none

### R-4

CRITERION: AC-01 When page text exceeds 3000 bytes, `text` returns output capped within 3000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when page text is 3000 bytes or shorter, `truncated` and `len` are absent.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` locally and `gh run view 46803623263 --repo michielvha/auth-refresh` / `gh run view --job 143196021235 --repo michielvha/auth-refresh --log` (Ubuntu 26.04 `AUTH_REFRESH_E2E=1 go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`), b8819ef36d283e2fe96a79510386686001d388ac, `TestTruncateUTF8` passed all 5 subtests (`short`, `exact_limit`, `over_limit_ascii`, `over_limit_multibyte_boundary`, `over_limit_multibyte_exact_rune`) locally and `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed in CI run 46803623263 job 143196021235 on `headSha` b8819ef36d283e2fe96a79510386686001d388ac covering `/short-text` and `/long-text` (`internal/lane/server.go:509-520,673-682`, `internal/lane/lane_e2e_test.go:281-304`), browser E2E ran in Linux CI rather than locally on macOS arm64

CRITERION: AC-02 When an element's inner HTML exceeds 6000 bytes, `html` returns output capped within 6000 bytes on a valid UTF-8 boundary, with `truncated: true` and `len` equal to the full byte length; when inner HTML is 6000 bytes or shorter, `truncated` and `len` are absent.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` locally and `gh run view 46803623263 --repo michielvha/auth-refresh` / `gh run view --job 143196021235 --repo michielvha/auth-refresh --log`, b8819ef36d283e2fe96a79510386686001d388ac, `TestTruncateUTF8` passed all 5 subtests locally and `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed in CI run 46803623263 job 143196021235 on `headSha` b8819ef36d283e2fe96a79510386686001d388ac covering `/long-html` `#short` and `#long` (`internal/lane/server.go:532-543,673-682`, `internal/lane/lane_e2e_test.go:306-327`), browser E2E ran in Linux CI rather than locally on macOS arm64

CRITERION: AC-03 When any visible non-password control's trimmed text exceeds 70 characters, `controls` returns that entry with `text` capped at 70 characters, `truncated: true`, and `len` equal to its full text length, and sets top-level `truncated: true`; when no returned control exceeds 70 characters, both `truncated` and `len` are absent from entries and `truncated` is absent from top-level output.
VERDICT: met
EVIDENCE: `gh run view 46803623263 --repo michielvha/auth-refresh` and `gh run view --job 143196021235 --repo michielvha/auth-refresh --log`, b8819ef36d283e2fe96a79510386686001d388ac, `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed in CI run 46803623263 job 143196021235 on `headSha` b8819ef36d283e2fe96a79510386686001d388ac verifying both `/controls-short-pass` (top-level `truncated` absent, entry `truncated` and `len` absent) and `/controls-long` (top-level `truncated: true`, `longbtn` capped at 70 chars with `truncated: true` and `len: 95`, short `ok` button omitting `truncated` and `len`) (`internal/lane/server.go:544-557,684-699`, `internal/lane/lane_e2e_test.go:329-398`), browser E2E ran in Linux CI rather than locally on macOS arm64

CRITERION: AC-04 A visible password input whose value exceeds 70 characters reports `text: "(filled)"` and omits both `truncated` and `len`, and does not trigger top-level `truncated: true`.
VERDICT: met
EVIDENCE: `gh run view 46803623263 --repo michielvha/auth-refresh` and `gh run view --job 143196021235 --repo michielvha/auth-refresh --log`, b8819ef36d283e2fe96a79510386686001d388ac, `TestLaneEndToEnd/text,_html,_and_controls_report_truncation_flags_accurately` passed in CI run 46803623263 job 143196021235 on `headSha` b8819ef36d283e2fe96a79510386686001d388ac verifying `/controls-short-pass` with a 90-character password filled into `#pw` returns `text: "(filled)"`, omits `truncated` and `len` on the entry and top-level `truncated`, and does not leak the password value (`internal/lane/server.go:687-696`, `internal/lane/lane_e2e_test.go:329-364`), browser E2E ran in Linux CI rather than locally on macOS arm64

CRITERION: AC-05 `skills/auth-refresh/references/workflow.md` documents the `truncated` and `len` fields and instructs the agent to switch to `textfull` or a narrower `html` selector when `truncated: true` is returned.
VERDICT: met
EVIDENCE: inspected `skills/auth-refresh/references/workflow.md:76-80` and ran `python3 -m unittest discover -s scripts -p 'test_*.py' -v`, b8819ef36d283e2fe96a79510386686001d388ac, line 80 documents `"truncated": true` and `"len"` for `text`, `html`, and `controls` and directs agents to switch to `textfull` or a narrower `html` selector when `"truncated": true` appears and all 8 workflow script tests passed (OK), none

## Sources

- [michielvha/auth-refresh#16](https://github.com/michielvha/auth-refresh/issues/16): Problem statement, current limits, and proposed `truncated` / `len` response fields and workflow guidance.
