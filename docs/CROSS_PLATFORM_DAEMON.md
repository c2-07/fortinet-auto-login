# Cross-Platform Daemon & Background Service Architecture

This document describes the design, implementation, and cross-platform service integration for the **Fortinet Auto-Login** background daemon across **macOS**, **Linux**, and **Windows**.

---

## 1. Operating Modes Overview

The background service operates under two complementary models:

```mermaid
flowchart TD
    subgraph Trigger Models
        Event[Event-Driven Triggers: Network Changes / Wi-Fi Roaming / DHCP Renewal]
        Poll[Continuous Polling Daemon: Interval-based Health Checks]
    end

    Event --> Dispatcher{autologin Background Engine}
    Poll --> Dispatcher

    Dispatcher --> Probe[Lightweight HTTP Probe]
    Probe --> Decision{Captive Intercepted?}
    Decision -- Yes --> AutoAuth[Silent Re-Authentication & Token Recovery]
    Decision -- No --> Sleep[Sleep / Await Next Event]
```

1. **Event-Driven Execution**: Triggered immediately on OS network changes (macOS `launchd` `WatchPaths`) or within `<= 2s` inside `-daemon` via a zero-packet local interface fingerprint and wall-clock sleep/wake watcher (`src/daemon.go`).
2. **Adaptive Polling & Keepalive**: In `-daemon` mode, outbound health probes start at `45s` (`daemon_interval_secs` in `config.json`, overrideable via `-i` or `FORTINET_INTERVAL`) and back off exponentially (`base → 2× → 4×`, capped at `5m`) while healthy, clamped so proactive `/keepalive?<magic>` refreshes run within 2 minutes of session expiry.

---

## 2. Platform-Specific Background Implementations

### 2.1 macOS: `launchd` LaunchAgent (`src/platform.go`)

On macOS, `autologin -service install` writes a `launchd` user LaunchAgent that runs `autologin -auto` on load, every `120s` as a fallback watchdog, and immediately whenever macOS updates network/DNS system configuration files via `WatchPaths`.

- **Plist Location**: `~/Library/LaunchAgents/com.fortinet.autologin.plist`
- **Watched Paths**:
  - `/Library/Preferences/SystemConfiguration/com.apple.airport.preferences.plist`
  - `/Library/Preferences/SystemConfiguration/NetworkInterfaces.plist`
  - `/Library/Preferences/SystemConfiguration/preferences.plist`
  - `/var/run/resolv.conf`
- **Generated Plist (`installDarwin`)**:
```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.fortinet.autologin</string>
    <key>ProgramArguments</key>
    <array>
        <string>/path/to/autologin</string>
        <string>-auto</string>
    </array>
    <key>StartInterval</key>
    <integer>120</integer>
    <key>WatchPaths</key>
    <array>
        <string>/Library/Preferences/SystemConfiguration/com.apple.airport.preferences.plist</string>
        <string>/Library/Preferences/SystemConfiguration/NetworkInterfaces.plist</string>
        <string>/Library/Preferences/SystemConfiguration/preferences.plist</string>
        <string>/var/run/resolv.conf</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/tmp/autologin.log</string>
    <key>StandardErrorPath</key>
    <string>/tmp/autologin.err.log</string>
</dict>
</plist>
```

**Service Commands:**
```bash
# Install and load LaunchAgent
autologin -service install

# Check service status
autologin -service status

# Uninstall LaunchAgent
autologin -service uninstall
```

---

### 2.2 Linux: `systemd` User Service (`src/platform.go`)

On Linux, `autologin -service install` deploys an unprivileged `systemd --user` service running the adaptive `-daemon` loop.

- **Unit File Location**: `~/.config/systemd/user/fortinet-autologin.service`
- **Generated Unit (`installLinux`)**:
```ini
[Unit]
Description=Fortinet Auto Login Daemon
After=network-online.target

[Service]
ExecStart=/path/to/autologin -daemon
Restart=always
RestartSec=5
StandardOutput=append:/tmp/autologin.log
StandardError=append:/tmp/autologin.err.log

[Install]
WantedBy=default.target
```

**Service Lifecycle Commands:**
```bash
# Install and enable user service
autologin -service install

# Check service status
autologin -service status
systemctl --user status fortinet-autologin.service

# Uninstall user service
autologin -service uninstall
```

---

### 2.3 Windows: Task Scheduler XML (`src/platform.go`, `src/elevate_windows.go`)

On Windows, `autologin -service install` automatically requests UAC elevation via `ShellExecuteExW` (`runas`) when needed, writes a Task Scheduler 1.2 XML definition encoded as **UTF-16LE with BOM** (`0xFF 0xFE`), registers it via `schtasks /create /tn FortinetAutoLogin /xml <tmp.xml> /f`, and starts it immediately (`schtasks /run /tn FortinetAutoLogin`).

- **Task Name**: `FortinetAutoLogin`
- **Action**: `<exe> -daemon`
- **Principal**: `InteractiveToken` / `LeastPrivilege`
- **Key Settings (`buildWindowsTaskXML`)**:
  - `DisallowStartIfOnBatteries`: `false` and `StopIfGoingOnBatteries`: `false` (runs on laptop battery)
  - `ExecutionTimeLimit`: `PT0S` (disables Windows' default 72-hour kill limit)
  - `Hidden`: `true` (no console popup window)
  - `MultipleInstancesPolicy`: `IgnoreNew`
  - `RestartOnFailure`: every `PT1M`, up to `3` attempts

**Service Lifecycle Commands:**
```powershell
# Install and start scheduled task
autologin.exe -service install

# Check service status
autologin.exe -service status
schtasks.exe /query /tn "FortinetAutoLogin" /fo list

# Uninstall scheduled task
autologin.exe -service uninstall
```

---

## 3. Inter-Process Synchronization & Advisory File Locking

Because the background daemon runs continuously while a user may execute manual CLI commands (e.g. `autologin`, `autologin -status`, `autologin -logout`), robust synchronization is critical to avoid race conditions and file corruption.

### Cross-Platform Locking Implementation

| Platform | System Mechanism | Implementation | Behavior on Contention |
| :--- | :--- | :--- | :--- |
| **macOS / Linux** | POSIX `flock(2)` | `syscall.Flock(fd, syscall.LOCK_EX \| syscall.LOCK_NB)` (`src/lock_unix.go`) | Non-blocking query returns `EWOULDBLOCK` if lock is held. |
| **Windows** | Win32 `CreateFile` | `syscall.CreateFile(..., sharemode=0)` (`src/lock_windows.go`) | Returns `ERROR_SHARING_VIOLATION` / `ERROR_LOCK_VIOLATION` if another process holds the handle. |

### Guarantees
1. **Crash Safety**: All locks are kernel-backed file descriptor locks. If a process panics or is killed with `SIGKILL`, the operating system immediately releases the lock.
2. **Deterministic CLI Coordination**: When `autologin` runs manually to perform a login or logout, it acquires the short-lived `auth.lock`. The daemon yields gracefully while the CLI completes its handshake.

---

## 4. Signal Handling & Clean Shutdown

The daemon catches standard termination signals to ensure lock cleanup and graceful exits:

- **macOS / Linux**: Listens for `SIGINT` (Ctrl+C) and `SIGTERM` (sent by `systemctl stop` or `launchctl unload`).
- **Windows**: Handles `CTRL_C_EVENT` and `CTRL_BREAK_EVENT` via console control handlers.
- **Cleanup Sequence**:
  1. Interrupts the current sleep timer.
  2. Completes any in-flight HTTP request.
  3. Releases file locks.
  4. Flushes and closes log file descriptors.
  5. Exits cleanly with status code `0`.

---

## 5. Centralized Logging & Log Streaming

All daemon events are formatted uniformly and written to the daemon log file (`/tmp/autologin.log` or `%TEMP%\autologin.log`).

### Consistent Log Format
```text
[HH:MM:SS] [TAG]     Message
```

### CLI Log Tools
```bash
# View last 40 lines of daemon activity
autologin -logs

# Live tail (stream) logs
autologin -logs -f

# Clear daemon log file
autologin -logs -clear
```

### Automatic Log Trimming (`src/logger.go`)
To protect local disk space, `rotateLogIfNeeded()` enforces a 2 MB size cap:
- When `autologin.log` exceeds **2 MB**, `autologin` trims the file in-place to keep the most recent **256 KB**.
