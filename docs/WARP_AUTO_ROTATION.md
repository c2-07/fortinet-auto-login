# Cloudflare WARP WireGuard Auto-Rotation Engine

This document details the diagnostics, architecture, and implementation of the **Cloudflare WARP Auto-Rotation Engine** (`src/warp.go`, invoked via `forti warp` / `forti -warp`), designed to establish reliable Cloudflare WARP WireGuard connectivity on enterprise and campus networks using Fortinet FortiGate firewalls.

> [!IMPORTANT]
> **Version Compatibility:** `forti warp` mode currently works **only with Cloudflare WARP CLI `2026.8.2115.0`** (build `2026-10-19`). It relies on version-specific `warp-cli` subcommands and output formats (`tunnel protocol set WireGuard`, `tunnel endpoint set`, `debug connectivity-check disable`, `tunnel stats`, and `tunnel rotate-keys`). Check your version with `warp-cli --version`.

---

## 1. Problem Statement: FortiGate DPI, SNI Filtering & UDP Blackholes

On campus and enterprise networks protected by Fortinet FortiGate firewalls, Cloudflare WARP fails in **two distinct ways** depending on the tunnel protocol:

### 1.1 Why MASQUE Fails Completely (SNI-Based DPI)

Modern Cloudflare WARP clients (`warp-cli 2026.x+`) default to the **MASQUE** protocol over HTTP/3 (QUIC/UDP on `443`, `500`, `1701`, `4500`, `4443`, `8443`, `8095`) with HTTP/2 fallback over TCP `443`, targeting Cloudflare's MASQUE Anycast pools (`162.159.198.0/24` for Consumer WARP and `162.159.197.0/24` for Zero Trust).

Empirical testing on a FortiGate campus network confirmed why **no MASQUE configuration succeeds** with the official client:

1. **Not IP-Blocked**: Raw TCP connections to `162.159.198.x:443`, `162.159.197.x:443`, and `188.114.96.x:443` succeed immediately, and TLS 1.3 + HTTP/2 handshakes complete normally when a benign SNI (e.g., `www.cloudflare.com`) is sent to those exact IPs.
2. **SNI-Based DPI Drop**: Both MASQUE HTTP/3 (`warp_edge::h3_tun`) and MASQUE HTTP/2 (`warp_edge::h2_tun`) emit the hardcoded plaintext TLS SNI **`consumer-masque.cloudflareclient.com`** (without ECH). FortiGate's SSL/Application Control inspects the `ClientHello` / QUIC Initial and silently drops the handshake across **every** transport mode (`h3-with-h2-fallback`, `h3-only`, `h2-only`), both Post-Quantum (PQ) and non-PQ handshakes, and all MASQUE ingress ports.
3. **Connectivity-Check Reset**: WARP's internal connectivity check to `https://engage.cloudflareclient.com/cdn-cgi/trace` is also terminated by FortiGate (`Connection reset by peer`), preventing the client from staying connected unless connectivity checks are disabled.

| Target IP:443 | TLS SNI Sent | Observed FortiGate Behavior |
| :--- | :--- | :--- |
| `162.159.198.2` | `www.cloudflare.com` | TLS 1.3 + ALPN `h2` succeeds |
| `162.159.198.2` | `consumer-masque.cloudflareclient.com` | TCP connects, TLS `ClientHello` silently dropped (timeout) |
| `162.159.197.1` | `www.cloudflare.com` | TLS 1.3 + ALPN `h2` → `HTTP/2 200` |
| `162.159.197.1` | `consumer-masque.cloudflareclient.com` | TCP connects, TLS `ClientHello` silently dropped (timeout) |
| `188.114.96.1` | `www.cloudflare.com` | TLS 1.3 + ALPN `h2` → `HTTP/2 200` |
| `188.114.96.1` | `consumer-masque.cloudflareclient.com` | TCP connects, TLS `ClientHello` silently dropped (timeout) |

### 1.2 Why Default WireGuard Fails (The UDP Blackhole Effect)

Switching to **WireGuard** eliminates plaintext TLS SNI completely (WireGuard sends raw Noise-protocol UDP packets), but default WireGuard still hits a second trap:

1. **Default Port Blocking**: FortiGate silently drops WireGuard UDP packets on default port `2408` to standard endpoints (e.g., `162.159.192.9:2408`).
2. **The False-Positive Trap**: Because UDP is connectionless, `warp-cli status` reports **`Connected`** as soon as the `utun` / `wg0` interface binds—even when `warp-cli tunnel stats` shows `Received: 0B`. All DNS lookups and HTTP traffic hang indefinitely.

```mermaid
sequenceDiagram
    autonumber
    participant Client as WARP Client (User)
    participant OS as OS Routing Table
    participant Firewall as FortiGate Firewall
    participant CF as Cloudflare Anycast Edge

    alt Default Protocol: MASQUE (H3 UDP / H2 TCP)
        Client->>Firewall: TLS/QUIC ClientHello (SNI: consumer-masque.cloudflareclient.com)
        Firewall--xCF: [SNI DPI Drop] Silently drops handshake on all ports
        Note over Client: Stuck in "Performing happy eyeballs" -> Fails
    else Default WireGuard (UDP:2408)
        Client->>OS: Route traffic through utun virtual interface
        Client->>Firewall: WireGuard packets (UDP:2408 to 162.159.192.x)
        Firewall--xCF: [UDP Blackhole] Silently drops packets (Received: 0B)
        Note over Client,OS: WARP CLI reports "Connected"<br/>Internet is 100% dead (DNS/HTTP time out)
    end
```

---

## 2. Solution: Forced WireGuard + Multi-Port Anycast Auto-Rotation

Because WireGuard has no plaintext TLS SNI, `forti -warp` explicitly switches WARP out of MASQUE into WireGuard, disables WARP's blocked internal connectivity check, and rotates across Cloudflare WireGuard Anycast IPs and firewall-friendly UDP ports until **live end-to-end HTTP traffic** succeeds.

### 2.1 Pre-Flight WARP Configuration (`src/warp.go`)

Before rotating endpoints, `FixAndConnectWarp()` prepares the WARP daemon:

1. **Fortinet Detection & Portal Auth**: Runs `DetectFortinetNetwork()`. If a Fortinet captive portal is unauthenticated, automatically logs in first so the portal doesn't block tunnel setup.
2. **Disable Blocked Connectivity Check**: Inspects `warp-cli settings list`; if internal connectivity checks are enabled, executes `warp-cli debug connectivity-check disable` and records `connectivity_check_was_enabled: true` in `~/.fortinet-autologin/warp_state.json` so `-warp-disconnect` / `-uninstall` can restore it later.
3. **Force WireGuard Protocol**: Executes `warp-cli tunnel protocol set WireGuard` to override the `MASQUE` default on modern `warp-cli` releases.

### 2.2 The 24-Endpoint Official Candidate Matrix

`src/warp.go` generates **24 official Cloudflare WireGuard candidates** from **6 documented Anycast IPs** across 2 `/24` ingress pools paired with **4 documented UDP ports**:

#### Official Anycast IP Pools (6 IPs across 2 Subnets)
- `162.159.192.0/24` (Consumer WARP): `162.159.192.1`, `162.159.192.2`, `162.159.192.3`
- `162.159.193.0/24` (Cloudflare One / Zero Trust WARP): `162.159.193.1`, `162.159.193.2`, `162.159.193.3`

#### Official WireGuard UDP Ports (4 Ports)
| Port | Protocol Association | Firewall Behavior |
| :---: | :--- | :--- |
| **500** | IPsec IKE | Widely permitted across enterprise firewalls for standard VPNs. |
| **4500** | IPsec NAT-Traversal | Commonly allowed alongside UDP `500`. |
| **1701** | L2TP | Often permitted for legacy VPN compatibility. |
| **2408** | Default WireGuard | Standard Cloudflare WARP WireGuard port (included as fallback). |

#### Priority Ordering
Six high-probability endpoints are always tested **first** before shuffling the remaining 18 combinations:
1. `162.159.192.1:500`
2. `162.159.192.1:4500`
3. `162.159.193.1:500`
4. `162.159.193.1:4500`
5. `162.159.192.1:1701`
6. `162.159.193.1:1701`

---

## 3. Rotation, Verification & Recovery Algorithm

```mermaid
flowchart TD
    Start([forti warp]) --> PreFlight["Disable connectivity-check &<br/>warp-cli tunnel protocol set WireGuard"]
    PreFlight --> Existing{"Already Connected &<br/>live HTTP OK?"}
    Existing -- Yes --> Done([Keep Active Tunnel])
    Existing -- No --> Generate["Build 24 Candidates<br/>(6 Priority + 18 Shuffled)"]
    Generate --> Budget{"Within 60s<br/>rotation budget?"}

    Budget -- Yes --> SetEP["warp-cli tunnel endpoint set IP:Port<br/>warp-cli connect"]
    SetEP --> StatsCheck["Poll status & tunnel stats<br/>(check Received != 0B)"]
    StatsCheck --> Probe{"3s Live HTTP Probe<br/>(1.1.1.1 / Firefox / Cloudflare 204)"}
    Probe -- Pass --> Done
    Probe -- "Fail / Blackholed" --> Disc["warp-cli disconnect"]
    Disc --> Budget

    Budget -- Exhausted --> RotateKeys["warp-cli tunnel rotate-keys<br/>Retry 162.159.192.1:500"]
    RotateKeys --> KeyOK{"Live HTTP OK?"}
    KeyOK -- Yes --> Done
    KeyOK -- No --> WiFiCycle["Cycle Wi-Fi (DHCP & NAT Reset)<br/>Re-auth Portal & Retry 3 Endpoints"]
    WiFiCycle --> RecOK{"Live HTTP OK?"}
    RecOK -- Yes --> Done
    RecOK -- No --> Reset["Reset WARP endpoint, protocol &<br/>connectivity-check settings"]
```

### Key Execution Stages

1. **Progressive Connection & Receive-Byte Polling (`warp-cli status` + `warp-cli tunnel stats`)**:
   - After `warp-cli connect`, `forti` uses a progressive connect timeout starting at `3.0s` on the first candidate and increasing by `+500ms` per switch up to `8.0s` (polling every `500ms`). As soon as `Connected` reports non-zero `Received:` bytes, it immediately proceeds to HTTP probing; if `Received: 0B` persists through ~60% of the current connect window, it still proceeds to HTTP probing so endpoints that require outbound traffic to finish the WireGuard handshake are tested before being marked blackholed.
2. **Parallel 3-Probe HTTP Verification (`testInternetConnectivity`, 3s timeout)**:
   - Does not trust `warp-cli status` alone. Runs all 3 probes concurrently with redirects disabled and a shared `3s` timeout (first valid response wins, canceling the rest):
     1. `https://1.1.1.1/cdn-cgi/trace` (expects HTTP `200`, bypasses DNS issues)
     2. `http://detectportal.firefox.com/success.txt` (expects HTTP `200` **and** exact body `"success"` to prevent captive-portal 200 false positives)
     3. `https://cp.cloudflare.com/generate_204` (expects HTTP `204`)
3. **Bounded Rotation Budget (`60s`)**:
   - Sweeping stops once `warpRotationBudget` (60 seconds) elapses so the CLI never hangs indefinitely on an offline network.
4. **Cryptographic Key Rotation Fallback**:
   - If the rotation budget finishes without a working endpoint, `forti` rotates the WireGuard keypair via `warp-cli tunnel rotate-keys` and retries `162.159.192.1:500`.
5. **Automated Cross-Platform Wi-Fi Cycle Recovery (`CycleWiFi`)**:
   - If traffic remains blackholed (e.g., due to a stale FortiGate NAT/session table entry), `forti` disconnects WARP, toggles the Wi-Fi adapter off for 2 seconds and back on (`networksetup -setairportpower` on macOS, `nmcli` / `rfkill` on Linux, PowerShell `Disable-NetAdapter` / `netsh` on Windows), waits 6 seconds for DHCP, re-authenticates with the Fortinet captive portal if needed, and retries `162.159.192.1:500`, `162.159.192.1:4500`, and `162.159.193.1:500`.
6. **Clean State Restoration (`resetWarpSettings`)**:
   - On failure, `-warp-disconnect`, or `-uninstall`, `forti` runs:
     - `warp-cli tunnel endpoint reset`
     - `warp-cli tunnel protocol reset`
     - `warp-cli debug connectivity-check enable` (if it was enabled prior to `-warp`, tracked via `~/.fortinet-autologin/warp_state.json`)

---

## 4. Usage Commands

### Connect WARP with Auto-Rotation
> Always run `forti -warp-disconnect` first if a stale or blocked WARP tunnel is active, as a blackholed tunnel can hide the Fortinet captive portal from detection.

```bash
forti -warp-disconnect
forti -warp
```

*Sample Output:*
```text
[DETECT] Checking network environment and Fortinet presence...
[OK]     Fortinet network detected (Gateway: 192.168.55.253)
[OK]     WARP internal connectivity check is already disabled.
[WARP]   Initializing intelligent Cloudflare WARP auto-rotation...
  Generated 24 candidate endpoint combinations across 6 Anycast IP pools (budget: 1m0s)
[WARP]   Testing endpoint [1/72]: 162.159.192.1:500...
  Verifying internet reachability through 162.159.192.1:500...
[WARN]   Endpoint 162.159.192.1:500 connected to tunnel but internet is unreachable (UDP blackholed).
[WARP]   Testing endpoint [5/72]: 188.114.96.1:500...
  Verifying internet reachability through 188.114.96.1:500...
[OK]     Success! Connected to Cloudflare WARP via 188.114.96.1:500 (Internet verified active)
```

### Disconnect WARP & Restore Native Network Settings
```bash
forti -warp-disconnect
```

*Sample Output:*
```text
[WARP]   Disconnecting Cloudflare WARP...
[OK]     Cloudflare WARP disconnected and default WARP settings restored.
```

---

## 5. Split-Tunneling & Safe Testing Tips (`warp-cli`)

* **Exclude Specific Domains (Consumer WARP)**: Cloudflare WARP on macOS/Linux/Windows does not support per-application split tunneling, only domain or IP exclusions. To keep specific developer tools or APIs outside the WARP tunnel:
  ```bash
  warp-cli tunnel host add example.googleapis.com
  warp-cli tunnel host list
  ```
* **Isolated SOCKS5 Testing (`proxy` mode)**: To test WARP endpoints without modifying OS-wide routing or DNS:
  ```bash
  warp-cli mode proxy
  curl --max-time 5 --proxy socks5h://127.0.0.1:40000 https://www.cloudflare.com/cdn-cgi/trace
  ```
  Switch back to full system tunneling with `warp-cli mode warp`.
