# System Architecture: Fortinet Auto-Login

This document details the software architecture, subsystem boundaries, data flow, concurrency model, and inter-process synchronization mechanisms of **Fortinet Auto-Login** (`forti`).

---

## 1. High-Level Subsystem Architecture

The application is structured into decoupled modules, separating CLI input handling, configuration management, network probing, captive portal interaction, background daemon lifecycle, and Cloudflare WARP rotation.

```mermaid
graph TD
    User([User / Shell / OS Scheduler]) --> CLI[CLI Entrypoint & Command Dispatcher: main.go]
    
    subgraph Core Subsystems
        CLI --> Config[Configuration Engine: config.go]
        CLI --> Lock[Process Locking & IPC: lock.go / lock_unix.go / lock_windows.go]
        CLI --> Detect[Network Detection & Probes: detect.go]
        CLI --> Net[Network Client & Failover: network.go]
        CLI --> Session[Session & Credentials: session.go / credentials.go]
        CLI --> Daemon[Daemon & Background Service: daemon.go / platform.go]
        CLI --> Warp[Cloudflare WARP Engine: warp.go]
    end

    subgraph External Interfaces
        Config -.-> ConfigFile[(~/.fortinet-autologin/config.json)]
        Lock -.-> LockFile[(/tmp/*.lock or %TEMP%/*.lock)]
        Session -.-> CredStore[(~/.fortinet-autologin/credentials.json)]
        Session -.-> SessionStore[(~/.fortinet-autologin/session.json)]
        Net --> Probes{{Cloudflare 204 & Direct Gateway IP:1000}}
        Net --> FortiGate{{Fortinet FortiGate Gateway :1003}}
        Warp --> WarpCLI{{Cloudflare WARP CLI / Daemon}}
    end
```

---

## 2. Module Responsibilities & Source Map

| Source File | Responsibility |
| :--- | :--- |
| `src/main.go` | CLI argument parsing, sub-command routing, colored terminal logging, interactive prompts, top-level error reporting. |
| `src/config.go` | Configuration schema (`appConfig`), persistent JSON storage (`config.json`), CLI `-config` overrides, factory defaults. |
| `src/detect.go` | Network environment inspection, Fortinet gateway detection, DNS/DHCP inspection, Wi-Fi SSID discovery. |
| `src/network.go` | HTTP probe engine, direct gateway IP fallback (`:1000`), fast retry backoff, TLS configuration, captive portal redirect extraction, `/fgtauth` login & `/logout`. |
| `src/session.go` | Session state persistence (`session.json`), magic token lifecycle, keepalive countdown parsing, session clearing. |
| `src/credentials.go` | Secure credential storage (`credentials.json`), terminal prompt fallback, `-clear-creds` wiping. |
| `src/lock.go`, `src/lock_unix.go`, `src/lock_windows.go` | Cross-platform advisory file locking (`syscall.Flock` on Unix, exclusive `syscall.CreateFile` on Windows) preventing race conditions. |
| `src/logger.go` | Timestamped logging, `ansiFilterWriter` ANSI stripping for background logs, and in-place 2 MB → 256 KB log trimming. |
| `src/daemon.go` | Adaptive polling daemon (`45s` base with exponential backoff up to `5m`), 2 s zero-packet local interface/wake watcher, and `-auto` fast-path handler. |
| `src/platform.go`, `src/elevate_*.go` | OS service management (`launchd` on macOS, `systemd` on Linux, Task Scheduler UTF-16LE XML + UAC elevation on Windows), SSID lookup, log viewer, `-uninstall`. |
| `src/warp.go` | Cloudflare WARP WireGuard enforcement (`warp-cli 2026.8.2115.0`), 24-endpoint official Anycast matrix rotation with progressive timeouts, parallel 3-probe HTTP verification, Wi-Fi cycle recovery, and `warp_state.json` restoration. |
| `src/upgrade.go` | Self-updater, GitHub Releases tag query, binary asset download, atomic binary replacement. |

---

## 3. Core Workflows & Sequence Diagrams

### 3.1 Authentication Workflow (Interactive & CLI)

When a user initiates login, `forti` loads or prompts credentials, acquires `auth.lock`, checks connectivity (falling back to direct gateway port `1000` if DNS is blocked), and completes the `/fgtauth` handshake:

```mermaid
sequenceDiagram
    autonumber
    actor User
    participant CLI as forti (CLI)
    participant Net as Network Engine
    participant Probe as Check URL (Default: cp.cloudflare.com/generate_204)
    participant FortiGate as FortiGate Gateway
    participant Store as Local Storage

    User->>CLI: forti
    CLI->>Store: Load saved credentials (prompt via term.ReadPassword if missing)
    CLI->>Net: getPortal()
    Net->>Probe: GET /generate_204
    alt Internet Reachable (HTTP 204)
        Probe-->>Net: 204 No Content
        Net-->>CLI: Already connected
        CLI->>User: [OK] Internet connected
    else Captive Portal Intercepted (JS redirect or 3xx /fgtauth, or :1000 fallback)
        Probe-->>Net: window.location="https://192.168.55.253:1003/fgtauth?<magic>"
        Net->>FortiGate: GET /fgtauth?<magic> (establish portal session)
        Net->>FortiGate: POST /fgtauth (4Tredir, magic, username, password)
        FortiGate-->>Net: 200 OK (Keepalive HTML with countdown)
        Net->>Store: Save session.json (0600 mode: scheme, host, magic, countdown, refreshed_at)
        Net-->>CLI: Auth success
        CLI->>User: [OK] Auth success (host=... magic=...)
    end
```

---

### 3.2 Adaptive Daemon & Unexpected Logout Recovery

The daemon watches local network interfaces and wall-clock jumps every `2s` (zero packets) and runs fast-path outbound probes on an adaptive backoff schedule (`45s` base → `2×` → `4×`, capped at `5m`, clamped so proactive `/keepalive?<magic>` refreshes are never missed):

```mermaid
sequenceDiagram
    autonumber
    participant Daemon as Adaptive Daemon
    participant Lock as daemon.lock / auth.lock
    participant Net as fastCheckAuthState()
    participant FortiGate as FortiGate Gateway

    Note over Daemon: Base interval 45s (backoff up to 5m) + 2s local interface/wake watcher
    Daemon->>Lock: Acquire exclusive daemon.lock
    loop On timer, interface change, or system wake
        Daemon->>Net: Single GET to primary check URL (default: cp.cloudflare.com/generate_204)
        alt HTTP 204 (Logged In)
            Net-->>Daemon: authStateLoggedIn
            Daemon->>FortiGate: maybeRefreshSession() -> GET /keepalive?<magic> (if within 2m of expiry)
            Note over Daemon: Back off interval (2x up to 5m, clamped to keepalive deadline)
        else Captive Redirect (Logged Out)
            Net-->>Daemon: authStateLoggedOut + portal URL
            Daemon->>Lock: Acquire auth.lock
            Daemon->>FortiGate: loginWithPortal() -> GET + POST /fgtauth
            FortiGate-->>Daemon: 200 OK (Session Restored)
            Note over Daemon: Reset interval to base (45s)
        else Offline / DNS Blocked
            Net-->>Daemon: authStateUnknown
            Daemon->>FortiGate: Escalate to DetectFortinetNetwork() + direct gateway :1000 fallback
        end
    end
```

---

## 4. Concurrency & Process Locking Architecture

To guarantee that multiple instances (e.g., a background `systemd` daemon and a manual `forti -status` CLI command) do not collide or corrupt session files, the application implements fine-grained advisory file locking.

### Lock Hierarchy

1. **`daemon.lock`**: Acquired exclusively by the running daemon process. Prevents multiple daemon processes from running concurrently.
2. **`auth.lock`**: Acquired during the login/logout handshake (short duration: ~100–300 ms). If the daemon is in the middle of re-authenticating, a manual CLI login waits or detects the in-flight operation.
3. **`warp.lock`**: Acquired while WARP Anycast endpoints are being rotated to prevent simultaneous network interface resets.

### Cross-Platform Locking Mechanics

- **Unix (macOS / Linux)** (`src/lock_unix.go`): Implemented using POSIX advisory locking via `syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)`. Locks are automatically released by the kernel if a process terminates or crashes unexpectedly.
- **Windows** (`src/lock_windows.go`): Implemented using the Win32 `syscall.CreateFile` API with sharing mode set to `0` (no sharing). Any competing process attempting to open the file receives `ERROR_SHARING_VIOLATION` or `ERROR_LOCK_VIOLATION`.

---

## 5. Memory Management & Performance Guarantees

1. **Single Native Binary**: Compiled Go executable (`go 1.26+`) with low RSS overhead and sub-5 ms startup latency.
2. **Deterministic Cleanup**: Sockets, HTTP response bodies, file descriptors, and advisory locks are released via scoped `defer` cleanup blocks on every exit path.
3. **Zero External Runtime Dependencies**: Builds as a self-contained static executable that runs out-of-the-box on clean OS installations without requiring Python, Node.js, or external OpenSSL shared libraries.
