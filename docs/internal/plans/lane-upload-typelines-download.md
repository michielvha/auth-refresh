---
status: complete
status_description: "All criteria met in R-4 (5203b32) including Linux browser-e2e CI run 46803624380; PR #30 ready for merge."
branch: feat/lane-upload-typelines-download
issue: https://github.com/michielvha/auth-refresh/issues/18
goal: "The Go browser lane supports upload, typelines, and download actions safely so remaining workflows can retire the old JS driver."
covers:
  - internal/lane/lane.go
  - internal/lane/server.go
  - internal/lane/lane_e2e_test.go
  - internal/lane/lane_test.go
  - skills/auth-refresh/references/workflow.md
---

# Plan: Lane actions for file upload, multi-line typing, and downloads

Add `upload`, `typelines`, and `download` actions to the Go lane driver in `internal/lane`, enforcing absolute existing paths on `upload`, `SafeOutFile` containment and `0600` permissions on `download`, and no content echoing in action replies.

## Context

### Owner summary

Two automation workflows on a host still depend on the legacy JS browser driver because the Go lane lacks three actions: `upload` and `typelines` (for sending Outlook mail with attachments and multi-line bodies in a rich editor) and `download` (for saving a generated GitHub App private key). Every other action those workflows use already exists in `internal/lane/server.go`.

This feature adds all three actions to `Command` (`internal/lane/lane.go`) and `server.act` (`internal/lane/server.go`):
- `upload`: accepts `selector`, `files` (non-empty list of existing absolute non-directory paths), and optional `chooser` (boolean). Without `chooser`, it calls Playwright's `SetInputFiles` on the matched `<input type="file">`. With `chooser: true`, it clicks the selector inside `ExpectFileChooser` and calls `SetFiles`, supporting hidden file inputs. It returns the uploaded file count and never echoes file contents.
- `typelines`: accepts `lines` (non-empty list of strings, where `""` represents a blank line). For each line it calls `Keyboard().InsertText(line)` when non-empty and presses `Enter` between lines (not after the last line, avoiding accidental form submission; callers wanting a trailing newline can include a trailing `""`). It returns the line count and never echoes the typed text.
- `download`: accepts `selector`, optional `file` (plain filename inside the lane's `out/` directory), and optional `ms` timeout. It clicks the selector inside `ExpectDownload`, checks `Download.Failure()`, resolves the destination through `SafeOutFile` (using `file` if supplied, or a sanitized basename of `SuggestedFilename()` falling back to `download.bin`), saves the file, sets mode `0600`, deletes Playwright's temporary download copy, and returns `filename` (suggested filename), `saved` (basename in `out/`), `path` (full path in `out/`), and `bytes` without ever returning file contents.

`internal/lane/lane_e2e_test.go` is updated to remove `download`, `upload`, and `typelines` from the "removed actions are gone" assertion (keeping `netdump` and `labels` refused) and to add end-to-end browser tests for each new action and its security boundaries. `skills/auth-refresh/references/workflow.md` is updated to list the three actions.

No checks have been run yet for this change. Validation is planned through unit tests in `internal/lane/lane_test.go` and real-browser end-to-end tests in `internal/lane/lane_e2e_test.go`. Independent spec review R-2 at `39fa66a` returned no findings (model identity unattested); this spec is awaiting owner acceptance. Acceptance authorizes task breakdown and implementation on a feature branch; shipping, merging, and releasing remain separate approvals.

### Background

**Harm statement:** Maintaining the legacy JS driver alongside the Go lane forces one host to keep two separate browser driver stacks for workflows that need file uploads, rich-editor multi-line typing, or downloads. That split duplicates maintenance and prevents retiring the JS driver. It does not heal on its own. The simplest alternative without adding these actions would be keeping the old JS driver running for Outlook and GitHub App workflows. Adding these three actions to the Go lane beats that alternative because the Go lane already provides the existing 18 actions, enforces `SafeOutFile` containment, socket permissions, and pinned browser verification, and only needs a small set of Playwright calls that `playwright-go v0.6201.1` already exposes.

Current repository state observed on `main`:
- `internal/lane/lane.go:15-29`: `Command` has no `Files`, `Chooser`, or `Lines` fields.
- `internal/lane/lane.go:102-111`: `SafeOutFile(out, name, fallback)` enforces that `name` is a plain basename inside `out` (rejecting path separators, `.`, and `..`).
- `internal/lane/server.go:325-334`: `startBrowser()` creates `BrowserNewContextOptions` without explicitly setting `AcceptDownloads` (Playwright defaults it to `true`).
- `internal/lane/server.go:464-556`: `server.act` handles `goto`, `click`, `clicktext`, `fill`, `fillcred`, `select`, `acceptnext`, `wait`, `waiturl`, `text`, `textfull`, `html`, `controls`, `shot`, `state`, `press`, `whoami`, `quit`.
- `internal/lane/lane_e2e_test.go:195-201`: `"removed actions are gone"` currently asserts that `"download"`, `"upload"`, `"netdump"`, `"labels"`, and `"typelines"` all return `unknown action`.
- `go.mod:5`: pins `github.com/mxschmitt/playwright-go v0.6201.1`, which exposes `Locator.SetInputFiles`, `Page.ExpectFileChooser`, `FileChooser.SetFiles`, `Keyboard.InsertText`, `Keyboard.Press`, `Page.ExpectDownload`, and `Download` (`SuggestedFilename`, `Failure`, `SaveAs`, `Delete`).
- `skills/auth-refresh/references/workflow.md:76-79`: documents the supported driver actions.

## Scope

In scope:
- Add `Files []string` (`json:"files,omitempty"`), `Chooser bool` (`json:"chooser,omitempty"`), and `Lines []string` (`json:"lines,omitempty"`) to `Command` in `internal/lane/lane.go`.
- Implement `upload`, `typelines`, and `download` in `internal/lane/server.go`, explicitly setting `AcceptDownloads: playwright.Bool(true)` in `startBrowser()`.
- Validate `upload` file paths (non-empty list, every path absolute, exists on disk, not a directory).
- Save `download` files strictly inside `s.paths.Out` via `SafeOutFile`, enforce `0600` file permissions, delete Playwright's temporary download file after saving, and never return file contents.
- Update `internal/lane/lane_e2e_test.go` (`removed actions are gone` keeps `netdump` and `labels`; add end-to-end tests for `upload` direct + chooser + bad paths, `typelines` with blank line, and `download` with mode `0600`, no content leak, and path-traversal refusal).
- Add unit tests in `internal/lane/lane_test.go` for upload path validation and download filename sanitization.
- Document `upload`, `typelines`, and `download` in `skills/auth-refresh/references/workflow.md`.

Out of scope:
- Re-introducing `netdump` or `labels` (they stay removed).
- Uploading directories or relative paths.
- Returning downloaded file contents in JSON responses (downloads can contain secrets such as GitHub App private keys).
- Migrating external host workflow scripts off the old JS driver (handled on the host after this release).

## Design

### Command schema (`internal/lane/lane.go`)

Extend `Command` with:
- `Files []string` (`json:"files,omitempty"`) for `upload`.
- `Chooser bool` (`json:"chooser,omitempty"`) for `upload`.
- `Lines []string` (`json:"lines,omitempty"`) for `typelines`.

### `upload` action (`internal/lane/server.go`)

Add `validateUploadFiles(files []string) ([]string, error)`:
- Reject empty `files` (`files must not be empty`).
- For each path `p`:
  - Require `p != ""` and `filepath.IsAbs(p)`; reject relative paths.
  - Run `st, err := os.Stat(p)`; fail if missing or unreadable, and fail if `st.IsDir()`.
  - Keep `filepath.Clean(p)`.

In `server.act` (`case "upload"`):
- Validate `c.Files` with `validateUploadFiles` before touching the page.
- Require `c.Selector != ""`.
- Resolve the selector locator (using the lane's selector locator helper; compatible with #17's ambiguity guard if present, or `first()` on `main`).
- If `c.Chooser` is false: call `loc.SetInputFiles(paths, playwright.LocatorSetInputFilesOptions{Timeout: ms(c.MS, actionTimeout)})`.
- If `c.Chooser` is true: call `fc, err := p.ExpectFileChooser(func() error { return loc.Click(playwright.LocatorClickOptions{Timeout: ms(c.MS, actionTimeout)}) }, playwright.PageExpectFileChooserOptions{Timeout: ms(c.MS, actionTimeout)})`, then `fc.SetFiles(paths)`.
- On success, set `out["files"] = len(paths)`. Never include file contents in `out` or errors.

### `typelines` action (`internal/lane/server.go`)

In `server.act` (`case "typelines"`):
- Reject `len(c.Lines) == 0` (`lines must not be empty`).
- Iterate `i, line := range c.Lines`:
  - If `line != ""`, call `p.Keyboard().InsertText(line)`; return immediately on error.
  - If `i < len(c.Lines)-1`, call `p.Keyboard().Press("Enter")`; return immediately on error. (Pressing Enter between lines rather than after the last line avoids submitting single-line forms; a caller that wants a trailing newline passes a trailing `""` element.)
- On success, set `out["lines"] = len(c.Lines)`. Never echo `c.Lines` back in `out`.

### `download` action (`internal/lane/server.go`)

In `startBrowser()` (`internal/lane/server.go:325-327`), set `AcceptDownloads: playwright.Bool(true)` explicitly on `BrowserNewContextOptions`.

Add `safeDownloadName(suggested string) string`:
- If `suggested` is empty, return `"download.bin"`.
- Extract `base := filepath.Base(strings.ReplaceAll(suggested, "\\", "/"))`.
- If `base == ""` or `base == "."` or `base == ".."` or `base == "/"`, return `"download.bin"`.
- Return `base`.

Factor the post-download persistence and cleanup into a small helper `saveDownload(dl downloadHandle, outDir, requestedFile string, out map[string]any) error` using a minimal internal `downloadHandle` interface (`SuggestedFilename() string`, `Failure() error`, `SaveAs(string) error`, `Delete() error`) satisfied by `playwright.Download`, so unit tests can assert `Delete()` runs on both success and failure.

In `server.act` (`case "download"`):
- Require `c.Selector != ""`.
- If `c.File != ""`, validate it up front with `SafeOutFile(s.paths.Out, c.File, "")` before clicking so a path-traversal `file` fails closed without triggering a click or download.
- Resolve the selector locator.
- Call `dl, err := p.ExpectDownload(func() error { return loc.Click(playwright.LocatorClickOptions{Timeout: ms(c.MS, actionTimeout)}) }, playwright.PageExpectDownloadOptions{Timeout: ms(c.MS, 30000)})`.
- Delegate to `saveDownload(dl, s.paths.Out, c.File, out)`:
  - Always clean up Playwright's temporary download copy via `defer func() { _ = dl.Delete() }()` so secret downloads do not linger in the browser's temp directory.
  - Check `if err := dl.Failure(); err != nil { return fmt.Errorf("downloading file: %w", err) }`.
  - Resolve destination `f`: if `requestedFile != ""`, call `SafeOutFile(outDir, requestedFile, "")`; otherwise call `SafeOutFile(outDir, safeDownloadName(dl.SuggestedFilename()), "download.bin")`.
  - Call `dl.SaveAs(f)`. On error, remove any partial file at `f` (`_ = os.Remove(f)`) and return the error.
  - Enforce `os.Chmod(f, 0o600)` (returning an error and removing `f` if `Chmod` fails, because downloads may be private keys).
  - Stat `f` for `size`.
  - Set `out["filename"] = dl.SuggestedFilename()`, `out["saved"] = filepath.Base(f)`, `out["path"] = f`, and `out["bytes"] = size`. Never include file contents in `out`.

### Failure, concurrency, and compatibility behavior

- **Concurrent requests:** `upload`, `typelines`, and `download` run under `s.mu` (`internal/lane/server.go:428-430`), preventing interleaved keyboard input or competing file-chooser/download listeners.
- **Partial failure:** If `upload` fails path validation or `download` fails `SafeOutFile` validation, no click happens. If `SaveAs` or `Chmod` fails on `download`, the partial file in `out/` is removed and `defer dl.Delete()` removes Playwright's temp copy. If `typelines` fails mid-sequence, it stops immediately and returns the error.
- **Retry / replay:** Calling `download` again with the same `file` overwrites the file in `out/` with `0600` permissions. Calling `upload` again replaces the input's file list. `typelines` appends at the current focus position, matching keyboard behavior.
- **Upgrade / rollback:** Purely additive actions on the driver socket. Existing callers and saved `sessions.json` files are unaffected.

### Release path

This change modifies the Go binary (`internal/lane/lane.go`, `internal/lane/server.go`) and skill documentation (`skills/auth-refresh/references/workflow.md`). Merging to `main` runs `.github/workflows/ci.yml` (`verify` and `browser-e2e`), then `version` and `.github/workflows/release.yml` to publish signed release archives and pin `auth-refresh.lock.json` and plugin manifests.

## Acceptance Criteria

- [x] AC-01: `upload` attaches one or more existing absolute files to a matched `<input type="file">` (and via `filechooser` when `chooser: true`), returns the file count without file contents, and rejects empty `files`, relative paths, missing files, and directories without clicking.
      Evidence: `TestValidateUploadFiles` locally and GitHub Actions `browser-e2e` run `46803624380` job `143196023568` (`5203b32`), `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed; confirmed in R-4.
- [x] AC-02: `typelines` inserts each line into the focused element with `Enter` between lines (preserving blank lines for `""` entries), returns `lines` count without echoing the text, and rejects an empty `lines` slice.
      Evidence: GitHub Actions `browser-e2e` run `46803624380` job `143196023568` (`5203b32`), `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed; confirmed in R-4.
- [x] AC-03: `download` triggers a download via the matched selector, saves it inside the lane's `out/` directory with mode `0600`, removes Playwright's temporary copy, returns `filename`, `saved`, `path`, and `bytes` without file contents, and rejects path-traversal values in `file` without clicking.
      Evidence: `TestSafeDownloadName` and `TestSaveDownload` locally and GitHub Actions `browser-e2e` run `46803624380` job `143196023568` (`5203b32`), `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed; confirmed in R-4.
- [x] AC-04: `netdump` and `labels` remain rejected as `unknown action`, and `skills/auth-refresh/references/workflow.md` lists `upload`, `typelines`, and `download`.
      Evidence: `workflow.md:76-80` inspection, 8/8 Python workflow tests locally, and GitHub Actions `browser-e2e` run `46803624380` job `143196023568` (`5203b32`), `TestLaneEndToEnd/removed_actions_are_gone` passed; confirmed in R-4.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Unit tests in `internal/lane/lane_test.go` (`TMPDIR=/tmp go test ./internal/lane/...`) cover `validateUploadFiles` (empty, relative, missing, directory, valid absolute files); E2E subtest in `internal/lane/lane_e2e_test.go` (`AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`) tests direct single-file and multi-file `upload` on `<input type="file" multiple>`, `chooser: true` upload on a hidden input triggered by a button with a click counter, and invalid-path refusal under `chooser: true` asserting zero clicks, verifying the page observes all uploaded filenames, returned `files` equals the uploaded count, and the reply omits file contents. |
| AC-02 | E2E subtest in `internal/lane/lane_e2e_test.go` focuses a `<textarea>`, sends `typelines` with `["first", "", "third"]`, asserts the textarea value equals `"first\n\nthird"` and reply contains `"lines": 3` without echoing `"first"` or `"third"`, and asserts empty `lines` fails. |
| AC-03 | Unit tests in `internal/lane/lane_test.go` cover `safeDownloadName` (normal, path-traversal, empty, backslash) and `saveDownload` with a fake `downloadHandle` proving `Delete()` runs on both success and `SaveAs`/`Failure` error; E2E subtest in `internal/lane/lane_e2e_test.go` downloads a secret-shaped file from the fake IdP (`Content-Disposition: attachment; filename="app-key.pem"`), verifies saved file content on disk inside `out/`, mode `0600`, response fields (`filename`, `saved`, `path`, `bytes`), absence of file contents in response, and refusal of `file: "../../escape.pem"` with `idp.count("/download")` unchanged. |
| AC-04 | E2E subtest `"removed actions are gone"` in `internal/lane/lane_e2e_test.go` verifies `netdump` and `labels` return `unknown action`; inspect `skills/auth-refresh/references/workflow.md` driver actions list and run `python3 -m unittest discover -s scripts -p 'test_*.py'`. |

## Tasks

- [x] T1 `internal/lane/lane_test.go`, `internal/lane/lane_e2e_test.go` - add failing unit tests for `validateUploadFiles`, `safeDownloadName`, and `saveDownload` cleanup (`Delete()` on success and error), update `"removed actions are gone"` to keep only `netdump` and `labels`, and add browser e2e subtests for `upload` (single, multi-file, `chooser: true`, invalid path with zero clicks), `typelines`, and `download` (mode `0600`, no content leak, path-traversal refusal with unchanged hit count); `TMPDIR=/tmp go test -count=1 ./internal/lane/...` fails because the helpers and fields do not exist yet (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./internal/lane/...` failed to build (`unknown field Files/Chooser/Lines in struct literal of type Command`, `undefined: validateUploadFiles`).
- [x] T2 `internal/lane/lane.go`, `internal/lane/server.go` - add `Files`, `Chooser`, and `Lines` to `Command`, set `AcceptDownloads: true`, and implement `upload`, `typelines`, `download`, `validateUploadFiles`, `safeDownloadName`, and `saveDownload`; `TMPDIR=/tmp go test -count=1 ./...`, `go vet ./...`, and `golangci-lint run` pass (AC-01, AC-02, AC-03, AC-04)
      Evidence: `TMPDIR=/tmp go test -count=1 ./...` (including `TestValidateUploadFiles`, `TestSafeDownloadName`, and `TestSaveDownload`), `go vet ./...`, and `golangci-lint run` (0 issues) passed; `TestLaneEndToEnd` skipped locally on macOS arm64 pending Linux `browser-e2e` CI.
- [x] T3 `skills/auth-refresh/references/workflow.md` - add `upload`, `typelines`, and `download` to the documented driver actions; `python3 -m unittest discover -s scripts -p 'test_*.py'` passes (AC-04)
      Evidence: `python3 -m unittest discover -s scripts -p 'test_*.py'` passed (Ran 8 tests OK).

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-01 | R-1 | spec | `f74a71a` | unknown | procedural | 2 should-fix and 1 nit findings (0 blocking); revising before acceptance |
| 2026-12-01 | R-2 | spec | `39fa66a` | unknown | procedural | clean (NO FINDINGS) |
| 2026-12-01 | R-2 | spec | `39fa66a` | n/a | n/a | accepted by owner |
| 2026-12-01 | R-3 | implementation | `2572771` | unknown | procedural | AC-01 to AC-04 not verified locally (unit/script tests passed; Linux browser-e2e pending) |
| 2026-12-02 | R-4 | implementation | `5203b32` | unknown | procedural | all criteria met (verified locally + Linux browser-e2e CI run 46803624380) |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Test Plan (AC-03), Acceptance Criteria (AC-03)
EVIDENCE: `docs/internal/plans/lane-upload-typelines-download.md:136` requires `download` to remove Playwright's temporary copy and reject path-traversal values in `file` without clicking, while the `AC-03` Test Plan row (`docs/internal/plans/lane-upload-typelines-download.md:145`) only verifies the saved file in `out/`, mode `0600`, response fields, absence of file contents, and refusal of `file: "../../escape.pem"`. Neither `dl.Delete()` nor zero download requests on bad `file` is checked, so an implementation that skips temporary-copy deletion or clicks before validating `file` passes the Test Plan.
PROPOSAL: Add a proof for temporary-copy cleanup (such as a unit test on a `saveDownload` helper with a fake download handle asserting `Delete()` runs on success and error) and assert in the E2E subtest that the fake IdP download hit count stays unchanged when `file: "../../escape.pem"` is refused.

FINDING: F-02
KIND: factual
SEVERITY: should-fix
WHERE: Test Plan (AC-01), Acceptance Criteria (AC-01)
EVIDENCE: `docs/internal/plans/lane-upload-typelines-download.md:134` requires `upload` to attach one or more existing absolute files, return the file count without file contents, and reject invalid `files` without clicking, while the `AC-01` Test Plan row (`docs/internal/plans/lane-upload-typelines-download.md:143`) checks only a single valid absolute file and bad-path refusal without verifying the returned `files` count, multi-file attachment, or that no click occurred on a `chooser: true` bad-path call.
PROPOSAL: Extend the `AC-01` Test Plan row to assert the returned `files` count, cover attaching multiple files, and verify with a page click counter that `chooser: true` with an invalid path fails without clicking.

FINDING: F-03
KIND: factual
SEVERITY: nit
WHERE: Context (Background)
EVIDENCE: `docs/internal/plans/lane-upload-typelines-download.md:35` says "the Go lane already provides the other twelve actions", whereas `internal/lane/server.go:467-554` implements 18 actions (all 18 are listed at `docs/internal/plans/lane-upload-typelines-download.md:41`) and `skills/auth-refresh/references/workflow.md:76-79` lists 16 actions.
PROPOSAL: Replace "the other twelve actions" with "the other 18 actions" or "the existing actions" to match `internal/lane/server.go:467-554`.

### R-2

NO FINDINGS

### R-3

CRITERION: AC-01 `upload` attaches one or more existing absolute files to a matched `<input type="file">` (and via `filechooser` when `chooser: true`), returns the file count without file contents, and rejects empty `files`, relative paths, missing files, and directories without clicking.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, commit `2572771a583fa69dbd241faa2f6a064656bfca77`, `TestValidateUploadFiles` passed and static inspection of `internal/lane/server.go:614-662` and `internal/lane/lane_e2e_test.go:200-305` matches the requirement, `TestLaneEndToEnd` was skipped in normal test runs and failed under `AUTH_REFRESH_E2E=1` because Playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js` missing) so browser attachment, chooser upload, reply payload, and zero-click rejection were not observed.

CRITERION: AC-02 `typelines` inserts each line into the focused element with `Enter` between lines (preserving blank lines for `""` entries), returns `lines` count without echoing the text, and rejects an empty `lines` slice.
VERDICT: not verified
EVIDENCE: `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, commit `2572771a583fa69dbd241faa2f6a064656bfca77`, static inspection of `internal/lane/server.go:664-683` and `internal/lane/lane_e2e_test.go:307-321` shows the implementation and E2E check exist, execution was not observed because Playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js` missing).

CRITERION: AC-03 `download` triggers a download via the matched selector, saves it inside the lane's `out/` directory with mode `0600`, removes Playwright's temporary copy, returns `filename`, `saved`, `path`, and `bytes` without file contents, and rejects path-traversal values in `file` without clicking.
VERDICT: not verified
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, commit `2572771a583fa69dbd241faa2f6a064656bfca77`, `TestSafeDownloadName` and `TestSaveDownload` passed (proving filename sanitization, `0600` mode, `Delete()` on success and error, and metadata without file contents), `TestLaneEndToEnd` failed under `AUTH_REFRESH_E2E=1` because Playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js` missing) so live browser download and zero-click path-traversal refusal were not observed.

CRITERION: AC-04 `netdump` and `labels` remain rejected as `unknown action`, and `skills/auth-refresh/references/workflow.md` lists `upload`, `typelines`, and `download`.
VERDICT: not verified
EVIDENCE: `python3 -m unittest discover -s scripts -p 'test_*.py'`, inspection of `skills/auth-refresh/references/workflow.md:76-80` and `internal/lane/server.go:468-563`, and `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd' ./internal/lane/`, commit `2572771a583fa69dbd241faa2f6a064656bfca77`, `workflow.md` lists `typelines`, `upload`, and `download` and all 8 Python script tests passed, `TestLaneEndToEnd` subtest `"removed actions are gone"` was not observed because Playwright driver 1.62.1 is not installed locally (`/Users/michielvh/Library/Caches/ms-playwright-go/1.62.1/package/cli.js` missing).

### R-4

CRITERION: AC-01 `upload` attaches one or more existing absolute files to a matched `<input type="file">` (and via `filechooser` when `chooser: true`), returns the file count without file contents, and rejects empty `files`, relative paths, missing files, and directories without clicking.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `gh run view --job 143196023568 --repo michielvha/auth-refresh --log` (run `46803624380`, `AUTH_REFRESH_E2E=1 go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`), commit `5203b32100af9b0bd62d8e6cdc9a129c42d020df`, `TestValidateUploadFiles` passed locally and `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed on Linux CI (0.45s) verifying direct single-file and multi-file upload, `chooser: true` upload on a hidden input, returned `files` count without file contents, and zero clicks on invalid-path refusal; none.

CRITERION: AC-02 `typelines` inserts each line into the focused element with `Enter` between lines (preserving blank lines for `""` entries), returns `lines` count without echoing the text, and rejects an empty `lines` slice.
VERDICT: met
EVIDENCE: `gh run view --job 143196023568 --repo michielvha/auth-refresh --log` (run `46803624380`, `AUTH_REFRESH_E2E=1 go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`), commit `5203b32100af9b0bd62d8e6cdc9a129c42d020df`, `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed on Linux CI (0.45s) verifying `["first", "", "third"]` produced `"first\n\nthird"` in the focused `<textarea>`, returned `"lines": 3` without echoing text, and rejected an empty `lines` slice; none.

CRITERION: AC-03 `download` triggers a download via the matched selector, saves it inside the lane's `out/` directory with mode `0600`, removes Playwright's temporary copy, returns `filename`, `saved`, `path`, and `bytes` without file contents, and rejects path-traversal values in `file` without clicking.
VERDICT: met
EVIDENCE: `TMPDIR=/tmp go test -count=1 -v ./internal/lane/...` and `gh run view --job 143196023568 --repo michielvha/auth-refresh --log` (run `46803624380`, `AUTH_REFRESH_E2E=1 go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`), commit `5203b32100af9b0bd62d8e6cdc9a129c42d020df`, `TestSafeDownloadName` and `TestSaveDownload` passed locally (verifying filename sanitization, `0600` mode, `Delete()` on success and error, partial-file removal, and no content leak) and `TestLaneEndToEnd/upload,_typelines,_and_download_actions_work_safely` passed on Linux CI (0.45s) verifying live download into `out/` with mode `0600`, `filename`/`saved`/`path`/`bytes` without file contents, and refusal of `file: "../../escape.pem"` with unchanged `/download` hit count; none.

CRITERION: AC-04 `netdump` and `labels` remain rejected as `unknown action`, and `skills/auth-refresh/references/workflow.md` lists `upload`, `typelines`, and `download`.
VERDICT: met
EVIDENCE: `gh run view --job 143196023568 --repo michielvha/auth-refresh --log` (run `46803624380`), `python3 -m unittest discover -s scripts -p 'test_*.py' -v`, and inspection of `skills/auth-refresh/references/workflow.md:76-80`, commit `5203b32100af9b0bd62d8e6cdc9a129c42d020df`, `TestLaneEndToEnd/removed_actions_are_gone` passed on Linux CI verifying `netdump` and `labels` return `unknown action`, all 8 Python script tests passed locally, and `workflow.md` lists `typelines`, `upload`, and `download`; none.

## Sources

- [michielvha/auth-refresh#18](https://github.com/michielvha/auth-refresh/issues/18): Motivation (retiring the legacy JS driver for Outlook and GitHub App workflows), action shapes, and `SafeOutFile` / no-secret-echo requirements.
