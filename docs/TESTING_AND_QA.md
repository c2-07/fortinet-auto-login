# Testing, Verification & QA Engineering Report

This document details the Go test suite, fixture verification, cross-platform Docker/Wine scripts, benchmarks, and CI quality gates for **Fortinet Auto-Login** (`autologin`).

---

## 1. Test Strategy & Architecture

All protocol parsing, network failover, adaptive daemon scheduling, advisory file locking, WARP command handling, and CLI behaviors are verified with Go's standard `testing` package (`go 1.26+`).

### Guiding Principles
1. **Zero External Network Dependency**: HTTP tests spin up local `net/http/httptest` servers bound to loopback (`127.0.0.1`), and subprocess CLI tests override `FORTINET_PORTAL_HOST` and `FORTINET_CHECK_URL` to unused loopback ports so tests never hit a live campus firewall.
2. **Mockable System Seams**: External commands (`cmdRunner`, `cycleWiFiFunc`) and local interface polling (`networkFingerprintFunc`, `localWatchInterval`) are package-level test seams, enabling deterministic tests without touching real Wi-Fi or WARP daemons.
3. **Race Safety & Cross-Platform Coverage**: Tests run with Go's race detector (`go test -race ./...`) locally and across macOS, Linux, and Windows runners in GitHub Actions.

---

## 2. Automated Test Suite Breakdown (57 Tests + 6 Benchmarks)

```mermaid
graph TD
    Root["Go Test Suite: 57 Tests + 6 Benchmarks"]
    Root --> PkgSrc["Package src/ (54 Tests, 6 Benchmarks)"]
    Root --> PkgTests["Package tests/ (3 Fixture Tests)"]

    PkgSrc --> F1["src/edge_cases_test.go (22 Tests)"]
    PkgSrc --> F2["src/fixes_test.go (8 Tests)"]
    PkgSrc --> F3["src/detect_test.go (6 Tests)"]
    PkgSrc --> F4["src/main_test.go (4 Tests)"]
    PkgSrc --> F5["src/warp_test.go (4 Tests)"]
    PkgSrc --> F6["src/config_test.go (3 Tests)"]
    PkgSrc --> F7["src/logout_detect_test.go (3 Tests)"]
    PkgSrc --> F8["src/utils_test.go (3 Tests)"]
    PkgSrc --> F9["src/daemon_test.go (1 Test)"]
    PkgSrc --> F10["src/benchmark_test.go (6 Benchmarks)"]

    PkgTests --> T1["tests/fixtures_test.go (3 Tests)"]
```

### 2.1 Suite Inventory

| File | Count | Scope |
| :--- | :---: | :--- |
| `src/edge_cases_test.go` | 22 tests | Corrupted JSON recovery, URL/HTML regex edge cases, ANSI log stripping, log trimming, concurrent logging, WARP output parsing edge cases, retry backoff. |
| `src/fixes_test.go` | 8 tests | `config.json` timeouts/failover & env overrides, SSID allow-list preservation & exact matching, proactive `/keepalive` refresh, WARP state restore on `-warp-disconnect` and failed Wi-Fi cycle, uninstall confirmation & safe shell `PATH` block removal, Windows UTF-16LE-with-BOM Task Scheduler XML generation. |
| `src/detect_test.go` | 6 tests | Captive portal redirect detection, detection cache invalidation, `makeClient()` TLS/timeout setup, default gateway hint parsing, direct gateway regex fallback, logout session cleanup. |
| `src/main_test.go` | 4 tests | Compiled CLI binary end-to-end tests: `-version`, `-h`, `-u` without `-p` (exit `1`), invalid flag (exit `2`), `-service status`, `-logout` unreachable (exit `1`), `-daemon`/`-keepalive`, `-status`, and OS-specific `-service install`/`uninstall`. |
| `src/warp_test.go` | 4 tests | 72-endpoint candidate generation & priority ordering, Anycast pool counts (12 IPs × 6 ports), `warp-cli settings list` connectivity-check parser, `ensureWarpConnectivityCheckDisabled()`. |
| `src/config_test.go` | 3 tests | Default config & persistence (`set-host` / `reset`), `-clear-creds` cleanup, exclusive `ProcessLock` acquisition and release. |
| `src/logout_detect_test.go` | 3 tests | `fastCheckAuthState()` (`204` fast path and captive redirect), `adaptiveSchedule` exponential backoff & keepalive deadline clamping, immediate daemon probe on local network fingerprint change. |
| `src/utils_test.go` | 3 tests | Keepalive `<b id="countdown">` extraction, 16-char hex `randomMagic()`, credentials save/load with `0600` permissions. |
| `src/daemon_test.go` | 1 test | Graceful context cancellation of the daemon loop. |
| `tests/fixtures_test.go` | 3 tests | HTML fixture verification against `tests/assets/captive_portal.html`, `keepalive.html`, `login_success.html`, and `login_failed.html`. |
| `src/benchmark_test.go` | 6 benchmarks | Micro-benchmarks for `randomMagic`, `extractCountdown`, `portalRe`, `generateCandidateEndpoints`, `loadConfig`, and loopback HTTP probing. |

---

## 3. Running Tests & Benchmarks Locally

Using the repository [`Makefile`](../Makefile):

```bash
make test         # Run full test suite (go test -v ./...)
make test-race    # Run full test suite with Go race detector (go test -race ./...)
make bench        # Run benchmarks (go test -bench=. -benchmem -run=^$ ./...)
make vet          # Run static analysis (go vet ./...)
```

---

## 4. Cross-Platform Docker Verification Scripts

Isolated Linux and Windows (Wine) integration scripts live in [`tests/`](../tests/):

### 4.1 Linux (`tests/docker_linux_test.sh`)
Runs inside a Debian/Go container:
- Executes `go test -v ./...` and builds `./autologin`.
- Verifies `systemd` user service unit creation and removal.
- Starts `autologin -daemon -interval 1s`, confirms `daemon.lock` mutual exclusion against a duplicate daemon while allowing manual CLI runs, verifies `/tmp/autologin.log`, tests `-logs -n 10` and `-logs -clear`, validates clean `SIGTERM` lock removal, and verifies stale lock recovery after `SIGKILL`.

### 4.2 Windows under Wine (`tests/docker_windows_test.sh` & `tests/Dockerfile.windows`)
Cross-compiles `GOOS=windows GOARCH=amd64 go build -o autologin.exe ./src`, builds a minimal `bcryptprimitives.dll` (`ProcessPrng`) shim for Wine, and verifies:
- PE binary execution (`-version`, `-help`, `-status`).
- Background `-daemon` execution, exclusive `CreateFile` (`sharemode=0`) lock contention, concurrent manual execution, `%TEMP%\autologin.log` output, and clean shutdown.

---

## 5. Continuous Integration (GitHub Actions)

The CI workflow ([`.github/workflows/ci.yml`](../.github/workflows/ci.yml)) runs on pushes (`main`, `feat/*`) and pull requests targeting `main` across `ubuntu-latest`, `macos-latest`, and `windows-latest` using the Go version pinned in [`go.mod`](../go.mod):

1. **Format Check** (Linux): `gofmt -l .` (must produce zero unformatted files).
2. **Static Analysis**: `go vet ./...`.
3. **Unit & CLI Tests**: `go test -v ./...`.
4. **Build Verification**: `go build -v -o autologin ./src`.

Release builds ([`.github/workflows/release.yml`](../.github/workflows/release.yml)) trigger on `v*` tags and cross-compile 6 static (`CGO_ENABLED=0`) artifacts (`linux`/`darwin`/`windows` × `amd64`/`arm64`) with `SHA256SUMS.txt`.
