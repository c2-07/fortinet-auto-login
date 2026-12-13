package main

import (
	"context"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	keepaliveRefreshMargin = 2 * time.Minute
	wakeJumpThreshold      = 15 * time.Second
)

// localWatchInterval controls how often the daemon checks local OS interface
// state and wall-clock jumps (zero network I/O). Overrideable in tests.
var localWatchInterval = 2 * time.Second

// networkFingerprintFunc returns a string representing active non-loopback
// interface addresses. Overrideable in tests.
var networkFingerprintFunc = networkFingerprint

// networkFingerprint snapshots all UP non-loopback interface IP addresses.
// It performs zero network I/O (<0.1ms) and changes immediately on Wi-Fi roam,
// DHCP renewal, interface toggle, or VPN/WARP state change.
func networkFingerprint() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var entries []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			entries = append(entries, iface.Name+"="+addr.String())
		}
	}
	sort.Strings(entries)
	return strings.Join(entries, ";")
}

// daemon runs a regular, event-aware monitoring loop:
//   - Local interface/IP changes and system sleep/wake are detected in <=2s
//     with zero network packets and trigger an immediate connectivity check.
//   - Outbound probes run on a regular fixed interval (default 10s), using a
//     fast-path HTTP check with a reused keep-alive client.
//   - When on a Fortinet network without internet, WARP (if installed and
//     connected or connecting) is disconnected before login and reconnected
//     via -warp mode only if it was originally active.
func daemon(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultDaemonIntervalSecs * time.Second
	}
	logf("\033[36m[DAEMON]\033[0m Starting background monitoring daemon (interval=%s)", interval)
	logf("\033[36m[INIT]\033[0m   Daemon started (interval=%s)", interval)

	rotateLogIfNeeded()

	client := makeClient()
	var wasFortinet bool
	lastFP := networkFingerprintFunc()
	lastWall := time.Now().Round(0)

	runCheck := func() time.Time {
		checkDaemonState(client, &wasFortinet)
		// Refresh baselines after check so WARP/network transitions or long
		// -warp reconnects initiated by us don't trigger a spurious immediate re-check.
		lastFP = networkFingerprintFunc()
		lastWall = time.Now().Round(0)
		return time.Now().Add(interval)
	}

	nextProbeAt := runCheck()

	watchInterval := localWatchInterval
	if interval < watchInterval {
		watchInterval = interval
	}
	watcher := time.NewTicker(watchInterval)
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			logf("\033[36m[DAEMON]\033[0m Gracefully stopped by signal.")
			return
		case <-watcher.C:
			nowWall := time.Now().Round(0)
			wallJump := nowWall.Sub(lastWall) > watchInterval+wakeJumpThreshold
			lastWall = nowWall

			fp := networkFingerprintFunc()
			netChanged := fp != lastFP
			lastFP = fp

			if netChanged || wallJump {
				reason := "network interface change"
				if wallJump {
					reason = "system wake"
				}
				logf("\033[36m[NET]\033[0m    Detected %s; verifying session immediately...", reason)
				InvalidateDetectionCache()
				nextProbeAt = runCheck()
				continue
			}

			if !time.Now().Before(nextProbeAt) {
				rotateLogIfNeeded()
				nextProbeAt = runCheck()
			}
		}
	}
}

func daemonWithTickHandler(ctx context.Context, interval time.Duration, tickFn func(*bool)) {
	logf("\033[36m[DAEMON]\033[0m Starting background monitoring daemon (interval=%s)", interval)
	logf("\033[36m[INIT]\033[0m   Daemon started (interval=%s)", interval)

	// Rotate log if it exceeded cap
	rotateLogIfNeeded()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var wasFortinet bool
	for {
		tickFn(&wasFortinet)

		select {
		case <-ctx.Done():
			logf("\033[36m[DAEMON]\033[0m Gracefully stopped by signal.")
			return
		case <-ticker.C:
		}
	}
}

func isAllowedSSID(allowedRaw string) bool {
	if len(parseSSIDList(allowedRaw)) == 0 {
		return true
	}
	current, err := getCurrentSSID()
	if err != nil {
		if strings.Contains(err.Error(), "Location Privacy") {
			// macOS blocked SSID detection; fall back to checking the portal directly.
			return true
		}
		// Disconnected from Wi-Fi.
		return false
	}
	return ssidMatches(allowedRaw, current)
}

// authenticateWithWarp acquires the auth lock, disconnects Cloudflare WARP
// first if warp-cli is installed and connected or trying to connect, performs
// the Fortinet portal login, and reconnects WARP via -warp mode only if WARP
// was originally active.
func authenticateWithWarp(client *http.Client, portalURL string, quiet bool) bool {
	authLock, err := acquireProcessLock("auth")
	if err != nil {
		return false
	}
	defer authLock.Release()

	warpWasActive := false
	var warpLock *ProcessLock
	if isWarpActive() {
		// Yield if a manual `forti -warp` operation is already in progress.
		warpLock, err = acquireProcessLock("warp")
		if err != nil {
			if !quiet {
				logf("\033[33m[WARN]\033[0m   Another WARP operation is currently active. Skipping login attempt.")
			}
			return false
		}
		defer warpLock.Release()

		warpWasActive = disconnectWarpForLogin(quiet)
		if warpWasActive {
			portalURL = ""
			client = makeClient()
		}
	}

	var ok bool
	if portalURL != "" {
		ok = loginWithPortal(client, portalURL, quiet, false)
	} else {
		ok = loginPortal(quiet, false)
	}
	if !ok {
		return false
	}

	if warpWasActive {
		logf("\033[36m[WARP]\033[0m   Reconnecting Cloudflare WARP via -warp mode...")
		if !reconnectWarpFunc() {
			logf("\033[33m[WARN]\033[0m   Fortinet login succeeded, but WARP reconnection failed.")
		}
	}
	return true
}

// checkDaemonState performs a fast-path check first and escalates to full
// Fortinet detection / login only when logged out or offline. Returns true
// when internet connectivity is healthy.
func checkDaemonState(client *http.Client, wasFortinet *bool) bool {
	if allowed := loadExistingSSID(); allowed != "" && !isAllowedSSID(allowed) {
		return true
	}

	state, portalURL := checkInternetState(client)
	switch state {
	case authStateLoggedIn:
		// Already logged in: skip DetectFortinetNetwork() (no 600ms gateway TLS probes)
		maybeRefreshSession(keepaliveRefreshMargin)
		return true

	case authStateLoggedOut:
		// FortiGate intercepted port 80 and already gave us the portal URL + magic token
		if !*wasFortinet {
			logf("\033[32m[NET]\033[0m    Fortinet captive portal intercepted; authenticating...")
			*wasFortinet = true
		}
		authenticateWithWarp(client, portalURL, true)
		return false

	default:
		// Offline, DNS blackholed, or WARP stalled: inspect fresh Fortinet presence
		InvalidateDetectionCache()
		det := DetectFortinetNetwork()
		if det.IsFortinetNetwork {
			if !*wasFortinet {
				if det.DeviceSerialNumber != "" {
					logf("\033[32m[NET]\033[0m    Fortinet network detected (device=%s, gateway=%s)", det.DeviceSerialNumber, det.GatewayIP)
				} else {
					logf("\033[32m[NET]\033[0m    Fortinet network detected (portal=%s)", det.CaptivePortalHost)
				}
				*wasFortinet = true
			}
			if det.InternetConnected {
				maybeRefreshSession(keepaliveRefreshMargin)
				return true
			}
			authenticateWithWarp(client, "", true)
			return false
		}
		if *wasFortinet {
			logf("\033[33m[WARN]\033[0m   Left Fortinet network. Monitoring...")
			*wasFortinet = false
		}
		return false
	}
}

func checkDaemonTick(wasFortinet *bool) {
	checkDaemonState(makeClient(), wasFortinet)
}

// autoRetryDelay controls the pause between retries in -auto mode when
// authentication fails (e.g., interface/DHCP still settling after WatchPaths).
var autoRetryDelay = time.Second

func runAutoMode() {
	rotateLogIfNeeded()

	// Flush detection cache so we always inspect fresh state upon an OS event trigger
	InvalidateDetectionCache()

	c, ok := loadCredentials()
	if !ok {
		if notifyCredentialsNeeded() {
			logf("\033[31m[FAIL]\033[0m   No creds. Run interactively.")
		}
		return
	}
	username = c.Username
	password = c.Password

	// Enforce SSID allow-list before spending time on network probes
	if !isAllowedSSID(c.SSID) {
		return
	}

	// Fast path: lightweight HTTP probe, zero gateway TLS probes if logged in
	client := makeClient()
	state, portalURL := checkInternetState(client)
	switch state {
	case authStateLoggedIn:
		maybeRefreshSession(keepaliveRefreshMargin)
		return

	case authStateLoggedOut:
		if !authenticateWithWarpRetry(client, portalURL) {
			logf("\033[33m[WARN]\033[0m   Auto-login attempt failed (captive portal intercepted)")
		}
		return
	}

	// Fallback when DNS is blackholed, offline, or WARP stalled
	det := DetectFortinetNetwork()
	if !det.IsFortinetNetwork || det.InternetConnected {
		if det.InternetConnected {
			maybeRefreshSession(keepaliveRefreshMargin)
		}
		return
	}

	if !authenticateWithWarpRetry(client, "") {
		logf("\033[33m[WARN]\033[0m   Auto-login attempt failed on Fortinet network")
	}
}

func authenticateWithWarpRetry(client *http.Client, portalURL string) bool {
	if authenticateWithWarp(client, portalURL, true) {
		return true
	}
	if autoRetryDelay > 0 {
		time.Sleep(autoRetryDelay)
	}
	return authenticateWithWarp(client, "", true)
}
