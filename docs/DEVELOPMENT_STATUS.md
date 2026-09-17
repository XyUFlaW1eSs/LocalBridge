# Development Status

## Current Phase

Phase 2 — Complete Core Product Functionality.

The initial repository audit was performed against commit `e86770d` on 2026-09-17. Existing planning, sprint, roadmap, and status documents were not used as completion evidence. The classifications below are based on current source code, fresh automated tests, build output, script inspection, and limited executable smoke checks.

## Verified Completed

| Area | Classification | Verification evidence |
| --- | --- | --- |
| Share sessions and unpredictable capability tokens | Completed | The file store creates one session per selection, uses random 256-bit identifiers/tokens, persists sessions, supports individual/all deletion, and invalidates deleted shares. Covered by file-module tests. |
| Direct file download and HTTP Range behavior | Completed | `http.ServeContent` supplies GET/HEAD, partial responses, invalid-range handling, content length, and streaming. Full/range/resume cases pass in `internal/modules/files`. |
| Resumable upload backend | Completed | Offset-based create/query/chunk/finalize flow, replay validation, restart recovery, hash validation, quota checks, and partial-file persistence are implemented and tested. |
| Upload approval and automatic receive policy | Completed | Pending/approve/reject and auto-accept paths are implemented without blocking an HTTP handler and covered by tests. |
| File/path safety baseline | Completed | Capability-scoped lookup, filename validation, traversal rejection, non-symlink source checks, receive-directory containment, file-count/size quotas, and relevant tests are present. |
| Settings persistence baseline | Completed | Versioned JSON storage, defaults, updates, reset, and listeners are implemented and the normal persistence/reset path is tested. |
| LAN-reachable public addressing | Completed | Deterministic interface discovery excludes unusable addresses, deprioritizes virtual/VPN adapters, supports persisted explicit selection with safe fallback, and constructs canonical share/receive URLs independently of the request Host. Focused tests cover IPv4/IPv6, forged Host, QR JSON/PNG, persistence, fallback, and no-address behavior. |
| Mobile share page | Completed | The session page lists all files, provides no-JavaScript open/download links, safely previews approved raster/video types, preserves attachment downloads and Range/HEAD semantics, and offers URL-based system sharing only as progressive enhancement. Active content such as HTML/SVG is not served inline. |
| Automated Go tests | Completed | `go test -count=1 ./...` passed on Windows with Go 1.26.5. Seventeen test files cover the main modules. |
| Build | Completed | The official `scripts/build.ps1` completed tests, vet, and a Windows executable build. The audit binary was 11,093,504 bytes. |

## In Progress

Receive-page workflow: expose a LAN upload URL and QR code in the Windows GUI, remove duplicate completed rows, and preserve approval/resume behavior.

## Remaining Work

### Core product functionality

| Area | Classification | Confirmed state / required work |
| --- | --- | --- |
| Clipboard text functionality | Partially completed | API, watcher, Windows read/write implementation, logging, and unit tests exist. A real Windows clipboard push/pull end-to-end check was not performed during this audit. |
| Desktop GUI | Partially completed | Embedded three-area GUI exists. Static resources are tested, but rendered WebView/browser behavior has not yet been verified in this audit. |
| File picker and drag-and-drop | Partially completed | Multi-file input and browser drag/drop handlers exist; rendered Windows/WebView interaction still needs smoke verification. |
| QR sharing and public URL generation | Completed | QR JSON/PNG and share/receive metadata use one canonical LAN base URL. The GUI exposes automatic or explicit address selection; no eligible address yields an explicit unavailable state rather than an invalid QR. Real-phone scanning remains an end-to-end verification item. |
| Mobile share page | Completed | Lists every session file with MIME/size, safe image/video presentation, open/download fallbacks, and progressive URL sharing. Browser/iPhone media and share interaction still requires hardware E2E verification. |
| Mobile upload page | Partially completed | Multi-file sequential upload, progress, approval polling, local resume state, and chunk resume exist. Browser/mobile runtime verification is still missing. |
| Receive records | Broken / requires correction | Windows UI concatenates completed uploads and receive records, so completed files can appear twice. Required grouping for files from one mobile selection is not modeled. |
| Settings behavior | Partially completed | Required toggles and LAN address selection exist and persist. Reset lacks a confirmation step; malformed settings currently fail application initialization instead of recovering safely. Receive directory is not user-selectable. |
| Security validation | Partially completed | Transfer/path/token protections, Host-independent public URLs, and many security tests exist. Browser security headers/origin protection are not on `main`; an incomplete unreviewed patch remains in orphan worktree `e03a`. |

### Windows integration

| Area | Classification | Confirmed state / required work |
| --- | --- | --- |
| System tray and close-to-tray | Partially completed | Win32 tray menu and WebView2 close interception exist, but require an explicit Windows runtime smoke test. |
| Startup integration | Partially completed | HKCU Run synchronization exists and unit tests cover command generation; real registry enable/disable/reconciliation has not been smoke-tested. |
| Explorer context menu | Broken / requires correction | Registry integration and running-instance HTTP handoff exist, but the displayed label is `通过 LocalBridge 分享`, not the required `通过 Su~ 分享`; multi-selection, spaces, Chinese, Unicode, and single-instance behavior still need real Explorer verification. |
| Notifications | Partially completed | Tray notifications and configurable system sounds exist. “Send” currently fires when a share is created, not when a remote download completes. |

### Stabilization and verification

1. Add rendered desktop/mobile UI tests and Windows runtime smoke checks.
2. Expand tests for LAN address filtering/selection, malformed settings recovery, browser security, receive grouping, and large-file behavior.
3. Run race-sensitive and representative end-to-end transfer checks, including interruption/resume.
4. Verify the required iPhone/iPad scenarios on real hardware or document the unavailable-hardware boundary explicitly.

### Build / Run / Release

| Area | Classification | Confirmed state / required work |
| --- | --- | --- |
| Run | Partially completed | The audit executable passed `-version` and `-check-config`. A full current-version launch was not performed because another user-installed LocalBridge process already owns the normal port and native startup mutates current-user integration state. `run.ps1` also assumes a repository `v0.1.0` output when no packaged executable is found. |
| Release | Broken / requires correction | Existing `dist` output is stale and contains many historical binaries. `release.ps1` copies the entire documentation tree, including temporary/planning material, and has not been verified from a clean workspace. No current release is accepted. |

Repository/documentation cleanup remains last, after functionality, stabilization, and release verification.

## Known Issues

1. Completed receive entries can be rendered twice in the desktop UI, and the receive page lacks its required upload QR/URL workflow.
2. Restoring all settings does not ask for confirmation.
3. Malformed settings JSON prevents startup.
4. Explorer context-menu wording does not match the product requirement.
5. Download-complete notification semantics are not implemented; current send notification means share creation.
6. A detached orphan worktree at `C:\Users\boyji\.codex\worktrees\e03a\LocalBridge` contains uncommitted, incomplete browser-security changes. It must be reviewed and either integrated in the correct later task or discarded; it is not accepted code.
7. The main worktree contains a pre-existing uncommitted `.gitignore` change; it is preserved as user-owned work.

## Verification State

- Git: `main` at `e86770d`; no additional local branches. Main has user-owned modifications to `AGENTS.md` and `.gitignore`.
- Tests: focused network/settings/files/app tests, mobile-page/inline-download tests, and `go test -count=1 ./...` passed on Windows/amd64.
- Lint/vet: `scripts/lint.ps1` passed; `scripts/build.ps1` also passed `go vet ./...`.
- Build: official Windows build succeeded after the mobile share-page implementation; reviewed audit executable size was 11,134,464 bytes.
- Executable smoke: `-version` and `-check-config -config configs/config.example.yaml` succeeded with redacted effective configuration output.
- Runtime GUI smoke: not yet completed. A different installed LocalBridge executable is currently running on port 8899, and no Playwright package is installed in this repository.
- Release verification: not run/accepted; current release workflow and `dist` contents require correction later.

## Current Task

程序开发工程师: expose the mobile upload URL and QR code in the Windows receive view and eliminate duplicate rendering of completed uploads while preserving receive approval and resumable-upload behavior.

## Next Task

Add explicit receive-session grouping for files selected in one mobile operation, with migration-compatible persistence and grouped Windows history.
