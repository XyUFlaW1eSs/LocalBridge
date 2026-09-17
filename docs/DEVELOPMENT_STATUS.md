# Development Status

## Current Phase

Phase 3 — Complete Windows Integration.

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
| Settings resilience and reset safety | Completed | The GUI confirms broad reset; reset persists defaults before notifying Windows-integration listeners. Malformed, oversized, and unsupported-version state is preserved in a private diagnostic backup before defaults are atomically installed, while ordinary I/O failures remain fatal. Windows and non-Windows replacement paths compile, and focused recovery/failure tests pass. |
| LAN-reachable public addressing | Completed | Deterministic interface discovery excludes unusable addresses, deprioritizes virtual/VPN adapters, supports persisted explicit selection with safe fallback, and constructs canonical share/receive URLs independently of the request Host. Focused tests cover IPv4/IPv6, forged Host, QR JSON/PNG, persistence, fallback, and no-address behavior. |
| Mobile share page | Completed | The session page lists all files, provides no-JavaScript open/download links, safely previews approved raster/video types, preserves attachment downloads and Range/HEAD semantics, and offers URL-based system sharing only as progressive enhancement. Active content such as HTML/SVG is not served inline. |
| Mobile upload entry | Completed | The Windows receive view ensures and reuses one active receiver, displays its canonical LAN URL and offline QR code, hides capability tokens as standalone fields, handles no-LAN state explicitly, and avoids duplicate rendering of completed uploads. |
| Receive-session grouping | Completed | Files from one mobile selection carry one persistent, validated session identity and appear as one expandable Windows history entry. Legacy uploads receive stable fallback identities, retry conflicts are rejected, and historical receive paths are safely reconstructed only from trusted store data. |
| Explorer single-instance handoff | Completed | The shell action is `通过 Su~ 分享`. A per-listener Windows named-object lease allows only one owner; contenders wait a bounded time and hand one complete multi-file batch to the existing loopback API with a stable idempotency key. Startup, timeout, cancellation, release, Unicode path, and platform-compile cases are tested. |
| Tray lifecycle logic | Completed | Close-to-tray policy, tray navigation, once-only exit requests, notification-loop cancellation, backend stop ordering, and stop-before-window behavior are isolated and tested. Windows and non-Windows targets build; real desktop interaction remains a manual verification boundary. |
| Download-complete notification semantics | Completed | Share creation no longer emits `FileSent`. A safe event is emitted only after a non-conditional HTTP 200 GET writes the complete verified file without cancellation, short write, or error; HEAD and all Range responses are excluded. Native message/sound selection and GUI wording match download completion. |
| Automated Go tests | Completed | `go test -count=1 ./...` passed on Windows with Go 1.26.5. Seventeen test files cover the main modules. |
| Build | Completed | The official `scripts/build.ps1` completed tests, vet, and a Windows executable build. The audit binary was 11,093,504 bytes. |

## In Progress

Windows settings reconciliation: make startup/Explorer integration updates transactional and observable so a registry failure cannot be reported as a successful persisted setting change.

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
| Receive records | Completed | Windows displays a reusable upload QR/URL, groups one mobile multi-selection under a persistent expandable session, keeps pending/failed controls within that session, and avoids duplicate completed rows. Real-device UI verification remains outstanding. |
| Settings behavior | Partially completed | Required toggles and LAN address selection persist; broad reset is confirmed, safely persisted, and notifies integration listeners. Malformed/oversized/future state recovers through a preserved diagnostic backup. Receive directory is not yet user-selectable, and real registry reconciliation still needs Windows smoke verification. |
| Security validation | Partially completed | Transfer/path/token protections, Host-independent public URLs, and many security tests exist. Browser security headers/origin protection are not on `main`; an incomplete unreviewed patch remains in orphan worktree `e03a`. |

### Windows integration

| Area | Classification | Confirmed state / required work |
| --- | --- | --- |
| System tray and close-to-tray | Partially completed | Win32 tray menu, WebView2 close interception, close-to-tray policy, view routing, once-only Exit, notification-loop cancellation, and stop ordering are implemented and unit-tested. Actual hide/reopen/menu/exit behavior still requires an explicit Windows desktop smoke test. |
| Startup integration | Partially completed | HKCU Run synchronization exists and unit tests cover command generation; real registry enable/disable/reconciliation has not been smoke-tested. |
| Explorer context menu | Partially completed | Registry enable/disable, exact `通过 Su~ 分享` label, quoted executable/config commands, multi-file Unicode validation, stable-idempotency handoff, and Windows named-object single-instance ownership are implemented and tested. Real Explorer interaction and multi-process smoke verification remain. |
| Notifications | Partially completed | Tray notifications and configurable system sounds exist. Send sound now follows a reliably completed full HTTP download; receive-complete and receive-request behavior remains. Actual Windows balloon/sound playback still needs desktop smoke verification. |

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

1. A settings change is persisted before native registry synchronization, and a registry failure is only logged; the GUI can therefore report success while startup/Explorer integration diverges from persisted state.
2. The former `e03a` browser-security changes are preserved as an unapplied `handoff-artifact` stash and are not accepted code.
3. The main worktree contains a pre-existing uncommitted `.gitignore` change; it is preserved as user-owned work.

## Verification State

- Git: `main`; no additional local branches. The only preserved user-owned worktree change is `.gitignore`.
- Tests: focused network/settings/files/app/web/native/launcher tests, settings recovery/failure/reset-listener tests, single-instance owner/contender/cancellation/release tests, tray close/routing/exit/stop tests, download-completion and no-false-positive event tests, mobile-page/inline-download tests, active-receiver/QR tests, receive-session and legacy-path migration tests, and `go test -count=1 ./...` passed on Windows/amd64. The race detector was unavailable because this Go environment has CGO disabled.
- Lint/vet: `scripts/lint.ps1` passed; `scripts/build.ps1` also passed `go vet ./...`.
- Build: official Windows build succeeded after download-notification correction. The affected file/native packages also compiled as Linux/amd64 test binaries.
- Executable smoke: `-version` and `-check-config -config configs/config.example.yaml` succeeded with redacted effective configuration output.
- Runtime GUI smoke: not yet completed. A different installed LocalBridge executable is currently running on port 8899, and no Playwright package is installed in this repository.
- Release verification: not run/accepted; current release workflow and `dist` contents require correction later.

## Current Task

程序开发工程师: make settings persistence and native startup/Explorer registry application transactional with rollback and explicit API failure behavior.

## Next Task

Enter stabilization: review and implement proportional browser-origin/security headers, then expand end-to-end transfer and runtime smoke verification.
