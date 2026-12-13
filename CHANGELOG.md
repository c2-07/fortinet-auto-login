# Changelog

All notable changes to `fortinet-auto-login` (`forti`) are documented in this file.

## [Unreleased]

## [v3.5.2] - 2026-12-13
- **Background Service `warp-cli` Resolution (macOS, Linux, Windows):** Added cross-platform fallback paths for `warp-cli` when `launchd`, `systemd`, or Task Scheduler runs with a minimal `PATH`, plus explicit `PATH` environment configuration in `launchd` and `systemd` service definitions.
- **Auto-Login Resilience & Logging:** Added retry on transient failure, log rotation, and ANSI-filtered logging in `-auto` mode so background failures are retried and recorded cleanly in `/tmp/autologin.log`.
- **Log Rotation Test Isolation:** Isolated `TestLogRotationSizeCap` to `t.TempDir()` so `go test` no longer overwrites `/tmp/autologin.log` with `AAAA...` padding.
- **Docs & Metadata:** Added MIT `LICENSE`, `CHANGELOG.md`, `llms.txt`, FAQ/troubleshooting guide, WARP CLI notice, `pkg.go.dev` module path, and GitHub Pages site.

## [v3.5.1] - 2026-12-13
- **WARP Rotation Performance:** Implemented progressive connect timeouts (`3.0s` initial, `+500ms` per switch up to `8.0s`, `500ms` poll interval) for faster Anycast endpoint sweeping.
- **Parallel Connectivity Verification:** Parallelized the 3-probe outbound HTTP verification in `testInternetConnectivity` with `DisableKeepAlives: true` and shared context cancellation, reducing blackhole detection from up to `9s` to a single `3s` window.

## [v3.5.0] - 2026-12-12
- Added modern subcommand CLI syntax (`forti login`, `forti status`, `forti service install`, `forti warp`, `forti logs`, `forti config`, etc.) while maintaining backwards compatibility with legacy flags (`-warp`, `-status`, `-service install`).

## [v3.4.0] - 2026-12-12
- Renamed CLI binary from `autologin` to `forti`.
- Updated monitoring daemon to perform lightweight 10-second `204` connectivity checks with keep-alive reuse.

## [v3.3.0] - 2026-11-30
- Trimmed WARP Anycast candidate pool to Cloudflare's 24 official WireGuard endpoints (`6` Anycast IPs × `4` UDP ports: `500`, `4500`, `1701`, `2408`).

## [v3.2.1] - 2026-11-23
- Fixed Windows Task Scheduler XML encoding to UTF-16LE with BOM for `schtasks /create /xml`.

## [v3.2.0] - 2026-11-23
- Added fast-path logout detection with zero-packet local interface/wake monitoring, proactive `/keepalive?<magic>` session refreshes, SSID allow-listing, WARP settings restoration via `warp_state.json`, and safe uninstall.

## [v3.1.0] - 2026-11-20
- Increased WARP endpoint settling duration and added `Received: 0B` UDP blackhole detection.
