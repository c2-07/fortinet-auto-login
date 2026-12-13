# fortinet-auto-login (`forti`)

[![Latest Release](https://img.shields.io/github/v/release/c2-07/fortinet-auto-login?label=release)](https://github.com/c2-07/fortinet-auto-login/releases/latest)
[![CI](https://github.com/c2-07/fortinet-auto-login/actions/workflows/ci.yml/badge.svg)](https://github.com/c2-07/fortinet-auto-login/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/c2-07/fortinet-auto-login)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)](#installation-takes-10-seconds)

**Automatic Fortinet (FortiGate) captive portal login CLI and background daemon for macOS, Linux, and Windows.**

`forti` (`fortinet-auto-login`) is a single-binary Go tool that automatically signs you into campus or office Fortinet FortiGate Wi-Fi captive portals (`/fgtauth`), refreshes sessions proactively with `/keepalive?<magic>` so your connection never drops, and helps establish reliable **Cloudflare WARP** WireGuard connectivity on restrictive FortiGate networks.

> **Documentation & Web Guide:** [c2-07.github.io/fortinet-auto-login](https://c2-07.github.io/fortinet-auto-login/) · **LLM Index:** [`llms.txt`](llms.txt) · **Changelog:** [`CHANGELOG.md`](CHANGELOG.md)

<img width="1462" height="919" alt="fortinet-auto-login CLI screenshot" src="https://github.com/user-attachments/assets/87e70954-728b-4462-aa9d-c99ab4e67793" />

---

## Problems Solved

| Common Issue / Symptom | How `forti` Solves It | Command |
| :--- | :--- | :--- |
| **FortiGate captive portal keeps logging me out** after a few hours or after laptop sleep | Native background service (`launchd` / `systemd` / Task Scheduler) watches network & wake changes every `2s` and runs lightweight `10s` HTTP `204` checks with proactive `/keepalive?<magic>` refreshes | `forti service install` |
| **Fortinet login page won't open** or DNS fails before authentication | Probes the FortiGate gateway directly on port `1000` (`http://<gateway>:1000/`) and submits credentials directly to `/fgtauth` without a browser | `forti` |
| **Cloudflare WARP stuck on `Connecting` / `Connectivity check failed`** on FortiGate Wi-Fi (MASQUE SNI drops) | Switches `warp-cli` from MASQUE to WireGuard, disables WARP's blocked internal connectivity check, and rotates across Cloudflare's 24 official WireGuard Anycast endpoints (`500`, `4500`, `1701`, `2408`) | `forti warp` |
| **Cloudflare WARP says `Connected` but has no internet (`Received: 0B`)** | Detects UDP blackholes via `warp-cli tunnel stats` + parallel 3-probe HTTP verification (`1.1.1.1`, Firefox portal, Cloudflare `204`), rotates endpoints with progressive `3s–8s` timeouts, and resets Wi-Fi DHCP/NAT state if needed | `forti warp` |
| **Active/stuck WARP tunnel blocks Fortinet captive portal login** | Automatically disconnects `warp-cli` before Fortinet re-authentication and reconnects via `forti warp` once logged in (only if WARP was previously active) | Automatic in `forti` & `forti daemon` |

---

## Main Features

- **One-Command Captive Portal Login:** Enter your username and password once; `forti` stores them locally with `0600` user-only permissions and signs you in automatically from then on.
- **Set-and-Forget OS Background Service:** Native integration for macOS (`launchd`), Linux (`systemd --user`), and Windows (Task Scheduler XML) that reacts to Wi-Fi switches, laptop wake-ups, and session timeouts automatically.
- **Proactive Session Keepalive:** Parses the FortiGate session countdown and refreshes `/keepalive?<magic>` before expiration so downloads, SSH sessions, video calls, and games stay uninterrupted.
- **Wi-Fi SSID Allow-List:** Restrict automatic logins to specific campus or office Wi-Fi networks (`forti -ssid "Campus-WiFi,Hostel-5G"`) so `forti` stays idle on home or mobile networks.
- **Cloudflare WARP WireGuard Connectivity & Auto-Recovery:** Configures WireGuard mode and sweeps official Cloudflare Anycast IP × UDP port pairs (`500`, `4500`, `1701`, `2408`) with progressive timeouts and parallel HTTP verification, restoring your prior WARP settings cleanly on disconnect or uninstall.
- **Works on Any Fortinet Campus or Office Gateway:** Point `forti` to any FortiGate portal host/port in one command (`forti config set-host <host:port>`).
- **Self-Updater & Clean Uninstaller:** Built-in in-place upgrades (`forti upgrade`) and zero-trace removal (`forti uninstall`).

---

## Installation (Takes ~10 Seconds)

Open your terminal and run the installer for your operating system:

### macOS & Linux
```bash
curl -fsSL https://raw.githubusercontent.com/c2-07/fortinet-auto-login/main/install.sh | bash
```

### Windows (PowerShell)
```powershell
irm https://raw.githubusercontent.com/c2-07/fortinet-auto-login/main/install.ps1 | iex
```

What the installer does:
- Detects your OS and CPU architecture (`amd64` / `arm64`) automatically.
- Downloads the latest pre-built `forti` binary from [GitHub Releases](https://github.com/c2-07/fortinet-auto-login/releases/latest).
- Adds `forti` to your `PATH` (open a new terminal window if `forti` isn't recognized immediately).

---

## Getting Started

### Step 1: Log In for the First Time
```bash
forti
```
On the first run, `forti` prompts for your Fortinet portal username and password, saves them locally (`~/.fortinet-autologin/credentials.json`, mode `0600`), and authenticates your session.

### Step 2: Turn On Automatic Background Login
```bash
forti service install
```
`forti` now runs quietly in the background whenever you log into your computer:
- **macOS:** Native `launchd` LaunchAgent (`~/Library/LaunchAgents/com.fortinet.autologin.plist`) that reacts immediately to Wi-Fi changes.
- **Linux:** User `systemd` unit (`~/.config/systemd/user/fortinet-autologin.service`) with `Restart=always`.
- **Windows:** Windows Task Scheduler 1.2 task (works on battery, no 72-hour kill limit, hidden window).

> To stop and remove the background service later, run `forti service uninstall`.

---

## Everyday Usage

### Check Connection & Session Status
```bash
forti status
```
Displays outbound internet reachability, Fortinet gateway detection (serial/gateway IP), and active session status.

### Only Auto-Login on Specific Wi-Fi Networks
```bash
forti -ssid "Campus-WiFi,Hostel-5G"
```
Clear the filter to allow all Wi-Fi networks again:
```bash
forti -ssid ""
```

### Switch Accounts or Log Out
```bash
forti logout                        # Log out of the current FortiGate session
forti login -u newuser -p newpass   # Update saved credentials and log in
forti clear-creds                   # Delete saved credentials & session cache
```

### Connect Cloudflare WARP on Restricted FortiGate Networks
```bash
forti warp              # Log in to Fortinet (if needed) and connect WARP via a working WireGuard endpoint
forti warp disconnect   # Cleanly disconnect WARP & restore default WARP settings/routing
```

> [!IMPORTANT]
> **Cloudflare WARP Version Compatibility:** `forti warp` mode currently works **only with Cloudflare WARP CLI `2026.8.2115.0`** (build `2026-10-19`), which is the version it is built and tested against. Because `forti warp` automates version-specific `warp-cli` subcommands and output formats (`tunnel protocol set WireGuard`, `tunnel endpoint set`, `debug connectivity-check disable`, `tunnel stats`, and `tunnel rotate-keys`), older or newer Cloudflare WARP releases may behave differently or fail until updated. Check your installed version with `warp-cli --version`.

`forti warp` switches WARP to WireGuard and sweeps Cloudflare's 24 official WireGuard Anycast endpoints (`6` IPs × `4` UDP ports: `500`, `4500`, `1701`, `2408`) using progressive connect timeouts (`3.0s → 8.0s`) and parallel 3-probe outbound HTTP verification until real traffic flows. When logging in via `forti` or `forti daemon`, if `warp-cli` is installed and connected or trying to connect, `forti` disconnects WARP first, completes the Fortinet login, and reconnects via `forti warp` (leaving WARP off if it was already disconnected).

### Use a Different Campus / Portal Address
```bash
forti config set-host 10.0.0.1:1003   # Save a new default gateway
forti config                          # View current settings
forti config reset                    # Reset back to defaults
```

### View Background Logs
```bash
forti logs          # Show last 40 log lines
forti logs -f       # Watch logs live (press Ctrl+C to stop)
forti logs clear    # Clear log history
```

### Update or Completely Uninstall
```bash
forti upgrade       # Download and install the latest release in-place
forti uninstall     # Remove background service, saved credentials, config, logs, PATH entry & binary
```
*(Pass `-y` with `forti uninstall` to skip the confirmation prompt.)*

---

## Command Reference

```text
forti [command] [flags]
```

> Legacy flag forms (e.g., `forti -warp`, `forti -status`, `forti -service install`) remain supported for backwards compatibility.

### Commands

| Command | Aliases / Legacy Form | Description |
| :--- | :--- | :--- |
| `forti` / `forti login` | | Log in to captive portal (prompts for credentials on first run) |
| `forti clear-creds` | `reset-creds`, `delete-creds`, `-clear-creds` | Delete saved credentials and active session cache |
| `forti logout` | `-logout`, `-l` | Log out of the current captive portal session |
| `forti status` | `detect`, `-status` | Show internet status, Fortinet gateway detection & active session |
| `forti service install` | `install`, `-service install` | Install the OS background service (macOS / Linux / Windows) |
| `forti service uninstall` | `service-uninstall`, `-service uninstall` | Remove the OS background service |
| `forti service status` | `service-status`, `-service status` | Check whether the background service is installed and running |
| `forti daemon` | `-daemon`, `-d` | Run the continuous monitoring daemon in the foreground (checks every `10s`) |
| `forti warp` | `-warp` | Auto-rotate Cloudflare WARP Anycast IPs & ports until connected (`warp-cli 2026.8.2115.0`) |
| `forti warp disconnect` | `warp-disconnect`, `-warp-disconnect` | Disconnect WARP and restore default WARP settings & routing |
| `forti logs` | `-logs` | View recent background service logs (use `-n <count>` or `-f` to follow) |
| `forti logs clear` | `forti logs -clear`, `-clean` | Clear the background log file |
| `forti config` | `-config` | Display active gateway host, timeouts, retries, SSID filter & probe URLs |
| `forti config set-host <h>` | `-config set-host <h>` | Permanently set campus gateway host (e.g., `192.168.55.253:1003`) |
| `forti config reset` | `-config reset` | Reset configuration to factory defaults |
| `forti upgrade` | `-upgrade` | Check GitHub Releases and upgrade the binary in-place |
| `forti uninstall` | `-uninstall` | Completely remove `forti`, its service, data, logs, and PATH entry (`-y` to skip prompt) |
| `forti version` | `-version`, `-v` | Print version, commit, and build timestamp |
| `forti help` | `-h`, `-help` | Show CLI usage and available commands/flags |

### Flags

| Flag | Shorthand | Description |
| :--- | :--- | :--- |
| `-username <user>` | `-u` | Portal username (use with `-p` to save credentials and log in) |
| `-password <pass>` | `-p` | Portal password (use with `-u`) |
| `-ssid "A,B"` | | Restrict background auto-login to specific Wi-Fi SSIDs (`""` to clear) |
| `-host <host:port>` | `-portal` | Temporarily override campus gateway host for a single run |
| `-interval <dur>` | `-i 10s` | Set polling interval for `forti daemon` (default: `10s` or `config.json`) |
| `-n <lines>` | | Number of log lines to display with `forti logs` (default: `40`, `0` for all) |
| `-follow` | `-f` | Stream background logs live with `forti logs` (like `tail -f`) |
| `-yes` | `-y` | Skip confirmation prompt with `forti uninstall` |

---

## Frequently Asked Questions (FAQ)

### How do I automatically log in to a Fortinet / FortiGate captive portal on macOS, Linux, or Windows?
Install `forti` with the one-line installer, run `forti` once to save your Fortinet portal credentials locally, and run `forti service install`. `forti` then runs as a native background service (`launchd` on macOS, `systemd` on Linux, Task Scheduler on Windows) that automatically detects captive portal redirects and logs you in without opening a browser.

### Why does Cloudflare WARP hang on `Connecting` or show `Connected` with `Received: 0B` on FortiGate Wi-Fi?
Modern `warp-cli` defaults to MASQUE (HTTP/3 & HTTP/2) with plaintext TLS SNI `consumer-masque.cloudflareclient.com`, which FortiGate Application Control / SSL Inspection often drops, while default WireGuard port `2408` can be silently blackholed (`Connected` with `Received: 0B`). Running `forti warp` forces WireGuard mode, disables WARP's blocked internal connectivity check, sweeps Cloudflare's 24 official Anycast endpoints across UDP ports `500`, `4500`, `1701`, and `2408`, and verifies live HTTP reachability before declaring success.

### Which version of Cloudflare WARP does `forti warp` support?
`forti warp` currently works only with **Cloudflare WARP CLI `2026.8.2115.0`** (build `2026-10-19`). Other `warp-cli` versions may change subcommand syntax or status/settings output formatting. Standard Fortinet captive portal login (`forti`, `forti service install`, `forti daemon`) does not require Cloudflare WARP and works independently.

### Does `forti` work on any university or office Fortinet gateway?
Yes. `forti` automatically follows FortiGate captive portal redirects (`fgtauth` / `magic` tokens) and falls back to probing the gateway directly on port `1000`. If your campus uses a custom gateway IP or port, run `forti config set-host <ip:port>` once to save it permanently.

### How does `forti` keep a Fortinet session alive without draining battery?
The background daemon inspects local network interface snapshots and wall-clock sleep/wake jumps every `2s` using zero network packets (`<0.1ms`), performs a reused keep-alive HTTP `204` check (`0`-byte body) every `10s`, and issues proactive `/keepalive?<magic>` refreshes before the FortiGate session countdown expires.

### How is `forti` different from browser extensions or Python/curl scripts?
Unlike browser extensions, `forti` works system-wide before a browser is even opened (keeping terminals, SSH, package managers, and background apps online) and handles direct gateway probing when DNS is blocked. Unlike ad-hoc `curl`/cron scripts, `forti` is a single native binary with zero runtime dependencies, OS-native background services, advisory file locking, SSID filtering, proactive `/keepalive` tracking, and WARP coordination.

### Are my Fortinet credentials stored securely?
Credentials are stored only on your local machine at `~/.fortinet-autologin/credentials.json` with strict user-only permissions (`0600`) and are never transmitted anywhere except directly to your Fortinet captive portal gateway. Run `forti clear-creds` or `forti uninstall` at any time to wipe them completely.

---

# Developer & Technical Guide

Everything below is intended for developers, contributors, and power users who want to customize, build, or inspect how `forti` works internally.

## Architecture Overview

- **Single-Binary Go CLI:** Written in Go (`go 1.26+`) with a minimal dependency footprint (`golang.org/x/term` for secure password input).
- **Fast-Path Logout Detection & Monitoring Daemon (`src/daemon.go`):**
  - **Zero-Packet Local Watcher:** Snapshots active non-loopback network interface addresses every `2s` (`<0.1ms`, zero network I/O) and monitors wall-clock jumps (`>15s`) to detect Wi-Fi roaming, DHCP renewals, VPN/WARP toggles, and sleep/wake events immediately.
  - **Regular 10s Connectivity Check:** Uses a reused HTTP keep-alive client against a `204` endpoint (`http://cp.cloudflare.com/generate_204` by default, `0`-byte body, ~25–55ms) every `10s` (configurable via `-i` / `config.json`), skipping heavy gateway TLS probes while logged in and issuing proactive `/keepalive?<magic>` refreshes before expiry.
  - **WARP-Aware Re-Authentication:** When on a Fortinet network without internet, checks if `warp-cli` is connected or connecting, disconnects WARP before portal authentication, and reconnects via `forti warp` only if WARP was originally active.
- **Fortinet Protocol Handling (`src/network.go`, `src/detect.go`, `src/session.go`):**
  - Parses captive portal redirects (`fgtauth` / `magic` tokens) and submits portal credentials directly.
  - Falls back to direct gateway probing when DNS is blackholed.
  - Tracks session `countdown` and `refreshed_at` to issue proactive keepalive requests before expiry.
- **Cross-Platform Service Integration (`src/platform.go`, `src/elevate_*.go`):**
  - **macOS:** `~/Library/LaunchAgents/com.fortinet.autologin.plist` watching SystemConfiguration `WatchPaths` + `StartInterval` fallback watchdog.
  - **Linux:** `~/.config/systemd/user/fortinet-autologin.service` running `forti -daemon` with `Restart=always`.
  - **Windows:** Task Scheduler 1.2 XML encoded as **UTF-16LE with BOM** (`schtasks /create /xml`), configured with `DisallowStartIfOnBatteries=false`, `StopIfGoingOnBatteries=false`, `ExecutionTimeLimit=PT0S`, `Hidden=true`, and `RestartOnFailure`.
- **Concurrency & State (`src/lock_*.go`, `src/credentials.go`, `src/logger.go`):**
  - Advisory OS file locks (`syscall.Flock` on Unix, exclusive `syscall.CreateFile` with `sharemode=0` on Windows) prevent overlapping `auth`, `daemon`, and `warp` operations.
  - All user state lives in `~/.fortinet-autologin/` with `0600` file permissions (`credentials.json`, `config.json`, `session.json`, `warp_state.json`).
  - Background logs strip ANSI escape codes and trim in-place to the last 256 KB once they exceed 2 MB.
- **Cloudflare WARP Auto-Rotation (`src/warp.go`, tested with `warp-cli 2026.8.2115.0`):**
  - Explicitly switches WARP to WireGuard (avoiding FortiGate SNI-based DPI drops on MASQUE's `consumer-masque.cloudflareclient.com` handshake), sweeps Cloudflare's 24 official WireGuard Anycast endpoints (`6` IPs across `162.159.192.0/24` and `162.159.193.0/24` × `4` UDP ports: `500`, `4500`, `1701`, `2408`) with progressive connect timeouts (`3.0s → 8.0s`, `500ms` poll interval), verifies real end-to-end connectivity using parallel 3-probe HTTP checks (`3s` shared timeout), temporarily disables WARP's internal connectivity check when needed, and restores original WARP settings on `forti warp disconnect` or `forti uninstall`.

---

## Configuration File & Environment Variables

Configuration is stored at `~/.fortinet-autologin/config.json` (created automatically on first write):

```json
{
  "portal_host": "192.168.55.253:1003",
  "check_urls": [
    "http://cp.cloudflare.com/generate_204"
  ],
  "daemon_interval_secs": 10,
  "request_timeout_secs": 4,
  "max_retries": 2
}
```

### Environment Variable Overrides
Overrides apply at runtime without modifying `config.json`:

| Variable | Effect |
| :--- | :--- |
| `FORTINET_PORTAL_HOST` | Overrides `portal_host` (lower precedence than `-host`) |
| `FORTINET_CHECK_URL` | Overrides `check_urls` with a single connectivity check URL |
| `FORTINET_INTERVAL` | Overrides `daemon_interval_secs` (integer seconds) |

---

## Building & Testing from Source

### Prerequisites
- Go `1.26` or newer (see [`go.mod`](go.mod))

### Common Commands
```bash
git clone https://github.com/c2-07/fortinet-auto-login.git
cd fortinet-auto-login

make build        # Build ./forti with version ldflags
make install      # Build and install to ~/.local/bin/forti
make test         # Run full test suite (go test -v ./...)
make test-race    # Run tests with Go race detector
make bench        # Run benchmarks
make vet          # Run go vet ./...
```

### Project Layout
```text
.
├── src/                # Main Go package (CLI, auth, daemon, detection, WARP, OS services, unit tests)
├── tests/              # Fixture-based protocol and HTML parsing tests
├── docs/               # In-depth architecture, protocol, and QA documentation
├── site/               # Static GitHub Pages landing page, sitemap, robots.txt, and JSON-LD
├── scripts/            # Helper & release scripts
├── install.sh          # macOS / Linux installer
├── install.ps1         # Windows PowerShell installer
├── llms.txt            # Concise LLM-readable repository index
├── CHANGELOG.md        # Release history
├── LICENSE             # MIT License
└── Makefile            # Build, test, race, benchmark, and lint targets
```

---

## Deep-Dive Documentation

Detailed specifications, protocol reverse-engineering notes, and test reports live in [`docs/`](docs/):

- [**Technical Specification**](docs/TECHNICAL_SPEC.md) — Platform matrix, CLI spec, security permissions.
- [**System Architecture**](docs/ARCHITECTURE.md) — Subsystems, Mermaid diagrams, advisory file locking.
- [**Fortinet Protocol Reverse Engineering**](docs/FORTINET_PROTOCOL.md) — `fgtauth` POST handshake, magic tokens, session keepalive.
- [**Campus Customization**](docs/CAMPUS_CUSTOMIZATION.md) — Multi-campus setup and prioritized probe failover.
- [**Cross-Platform Daemon**](docs/CROSS_PLATFORM_DAEMON.md) — Deep dive into macOS, Linux, and Windows services.
- [**Cloudflare WARP Auto-Rotation**](docs/WARP_AUTO_ROTATION.md) — UDP blackhole detection, progressive timeouts, and 24 official WireGuard Anycast endpoints.
- [**Testing & QA Engineering**](docs/TESTING_AND_QA.md) — Test harness, automated test suite, and verification.

---

## License

Released under the [MIT License](LICENSE).
