# Campus Customization & Failover Endpoints Guide

This guide explains how to customize **Fortinet Auto-Login** (`autologin`) for different university campuses, corporate offices, or branch locations, and how the multi-endpoint failover engine ensures high availability even when primary external check services experience outages.

---

## 1. Why Campus Customization is Required

Fortinet FortiGate firewalls are deployed globally, but network administrators configure them with institutional variations:

1. **Subnet & Gateway Addressing**: Different institutions allocate distinct private subnets to captive portal interfaces (e.g. `192.168.55.253`, `10.100.0.1`, `172.20.10.1`, or internal FQDNs like `firewall.university.edu`).
2. **Management Ports**: While HTTPS port `1003` is the standard FortiGate portal port, some networks use HTTP port `1000`, `8090`, `8443`, or standard `443`.
3. **Upstream Internet Censorship & CDN Outages**: Individual connectivity probe endpoints (like Mozilla's `detectportal.firefox.com`) can experience DNS throttling, regional blocking, or CDN downtime.

---

## 2. Configuration Architecture

`autologin` maintains a central configuration file at:
- **macOS / Linux**: `~/.fortinet-autologin/config.json`
- **Windows**: `%USERPROFILE%\.fortinet-autologin\config.json`

### Default Configuration Schema

When initialized without a config file, `autologin` uses the following defaults (defined in `src/config.go`):

```json
{
  "portal_host": "192.168.55.253:1003",
  "check_urls": [
    "http://cp.cloudflare.com/generate_204"
  ],
  "daemon_interval_secs": 45,
  "request_timeout_secs": 4,
  "max_retries": 2
}
```

Additional fallback probe URLs can be appended to `check_urls` in `config.json` for multi-CDN failover.

---

## 3. Connectivity Probes & Failover Endpoints

By default, `autologin` uses a single lightweight `204 No Content` probe (`http://cp.cloudflare.com/generate_204`) to minimize latency and payload size. You can append extra fallback URLs to `check_urls` in `config.json`; `getPortal()` (`src/network.go`) walks `check_urls` in order (retrying each up to `max_retries` times) and stops on the first conclusive answer.

`classifyCheckResponse()` (`src/network.go`) recognizes all standard OS/browser captive-portal check formats:

| Format / Provider | Example Endpoint URL | Expected Healthy Response |
| :--- | :--- | :--- |
| **Cloudflare Anycast (Default)** | `http://cp.cloudflare.com/generate_204` | HTTP `204 No Content` |
| **Google Global Cache** | `http://connectivitycheck.gstatic.com/generate_204` | HTTP `204 No Content` |
| **Mozilla / Fastly** | `http://detectportal.firefox.com/success.txt` | HTTP `200 OK` with body `success` |
| **Apple CDN / Akamai** | `http://captive.apple.com/hotspot-detect.html` | HTTP `200 OK` containing `<TITLE>Success</TITLE>` |
| **Microsoft Azure** | `http://www.msftconnecttest.com/connecttest.txt` | HTTP `200 OK` starting with `Microsoft Connect Test` |

### Failover Algorithm

```mermaid
flowchart TD
    Start([Probe Network]) --> Loop["Walk check_urls in priority order<br/>(up to max_retries per URL)"]
    Loop --> Classify{classifyCheckResponse}
    Classify -- "Captive Redirect (JS window.location or 3xx /fgtauth)" --> TriggerAuth([Trigger Auto-Login])
    Classify -- "Healthy (204 or recognized 200 body)" --> Alive([Internet Verified Active])
    Classify -- "Timeout / Error / Unrecognized" --> Next{More check_urls?}
    Next -- Yes --> Loop
    Next -- No --> Direct["probeDirectGateway():<br/>GET http://&lt;gwIP&gt;:1000/ then https://&lt;portal_host&gt;/fgtauth"]
    Direct -- "Portal URL found" --> TriggerAuth
    Direct -- "Failed" --> Offline([Network Unreachable / Gateway Down])
```

1. `getPortal()` queries each URL in `check_urls` in order (starting with `http://cp.cloudflare.com/generate_204` by default).
2. If the response indicates **captive portal interception** (a `window.location="..."` JavaScript redirect or a `3xx` `Location` header containing `/fgtauth`), probing stops immediately and passes the portal URL to `loginWithPortal()`.
3. If a URL is **unreachable, times out, or returns an unrecognized response**, `getPortal()` moves on to the next URL in `check_urls`.
4. If every URL in `check_urls` fails (for example when unauthenticated DNS is blackholed), `probeDirectGateway()` probes `http://<gateway_ip>:1000/` directly (trying both the configured `portal_host` IP and the local subnet `.1` gateway hint) and then `https://<portal_host>/fgtauth`.

---

## 4. Configuration Management via CLI

`autologin` provides dedicated CLI commands to inspect and update configuration settings:

### View Current Configuration
```bash
autologin -config
```
*Output:*
```text
=== Campus & Engine Configuration ===
Config File:          /Users/username/.fortinet-autologin/config.json
Campus Gateway Host:  192.168.55.253:1003
Daemon Interval:      45s (used when -interval is not given)
Request Timeout:      4s
Max HTTP Retries:     2
Allowed Wi-Fi SSIDs:  Any network (change with: autologin -ssid "A,B")

Connectivity Check Endpoints (Primary & Fallbacks):
  [1] http://cp.cloudflare.com/generate_204 (Primary)

Edit the config file directly to change timeouts, retries, interval or check URLs.
```

### Update Campus Gateway Host
To point `autologin` to a different campus gateway IP or port:
```bash
autologin -config set-host 10.0.1.1:1003
```
*Output:*
```text
[OK]     Updated campus gateway host to: 10.0.1.1:1003
```

### Reset to Factory Defaults
To restore original default campus settings:
```bash
autologin -config reset
```

### Temporary Host Override (Single Run)
If you are temporarily connected to another campus network or testing a gateway:
```bash
autologin -host 172.16.0.254:1003
```

---

## 5. Environment Variable Overrides

For headless servers, Docker containers, or CI/CD pipelines, settings can be overridden via environment variables without modifying `config.json`:

| Environment Variable | Description | Example |
| :--- | :--- | :--- |
| `FORTINET_PORTAL_HOST` | Overrides `portal_host` (lower precedence than `-host`). | `export FORTINET_PORTAL_HOST="10.20.0.1:1003"` |
| `FORTINET_CHECK_URL` | Overrides `check_urls` with a single connectivity check URL. | `export FORTINET_CHECK_URL="http://intra.campus.edu/check"` |
| `FORTINET_INTERVAL` | Overrides `daemon_interval_secs` (integer seconds). | `export FORTINET_INTERVAL="45"` |

---

## 6. Real-World Customization Examples

### Scenario A: University with Alternate Subnet (`10.10.1.1:1003`)
```bash
autologin -config set-host 10.10.1.1:1003
autologin
```

### Scenario B: Multi-CDN / Custom Intranet Probes
Edit `~/.fortinet-autologin/config.json`:
```json
{
  "portal_host": "192.168.10.1:8090",
  "check_urls": [
    "http://cp.cloudflare.com/generate_204",
    "http://connectivitycheck.gstatic.com/generate_204",
    "http://detectportal.firefox.com/success.txt"
  ],
  "daemon_interval_secs": 30,
  "request_timeout_secs": 3,
  "max_retries": 3
}
```
All CLI runs and the background daemon read `config.json` automatically on each check or startup.
