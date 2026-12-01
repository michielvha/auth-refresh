# Repository instructions

Read the personal conventions at
https://github.com/vhco-pro/docs/blob/e79eaa6a0126f2e8ddca2cf14e3db3067b244cc7/AGENTS.md
and follow the task routes there before implementation.

For all code, read conventions/coding.md at that revision.
To specify, plan or implement a feature, read conventions/feature-documents.md.
For Go, also read conventions/go.md; for images, conventions/containers.md;
for CI and releases, conventions/delivery.md and knowledge/shared-delivery.md.
For TypeScript, read conventions/typescript.md; for React, also read conventions/react.md,
including when specifying or reviewing those parts of a feature.
For PHP, read conventions/php.md, including when specifying or reviewing a PHP feature.
When onboarding or bootstrapping, read the matching guides/ page.

Load only the relevant documents. If they are inaccessible, report it and stop.
Preserve this repository's local instructions; report a conflict instead of
silently overriding either source.

## Local commands and constraints

- Unit tests: `TMPDIR=/tmp go test ./...` (short `TMPDIR` avoids the macOS Unix domain socket path limit in `cmd/auth-refresh`).
- Static checks: `go vet ./...` and `golangci-lint run`.
- Browser end-to-end tests: `go run ./cmd/auth-refresh setup` once to install the pinned Playwright driver and Chromium, then `AUTH_REFRESH_E2E=1 TMPDIR=/tmp go test -count=1 -v -run 'TestLaneEndToEnd|TestProbe' ./internal/lane/`.
- Workflow script tests: `python3 -m unittest discover -s scripts -p 'test_*.py'`.
