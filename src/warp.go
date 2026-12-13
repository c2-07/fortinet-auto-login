package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// cmdRunner executes commands for WARP operations, mockable in tests.
var cmdRunner = func(name string, args ...string) ([]byte, error) {
	if name == "warp-cli" {
		if resolved, err := warpLookPath(name); err == nil {
			name = resolved
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// cycleWiFiFunc toggles Wi-Fi for WARP recovery, overrideable in tests.
var cycleWiFiFunc = CycleWiFi

// warpRotationBudget caps total time spent sweeping Anycast endpoints in -warp.
var warpRotationBudget = 60 * time.Second

// warpFallbackCandidates returns OS-specific standard installation paths for
// warp-cli when background service managers (launchd, systemd, Task Scheduler)
// run with a minimal PATH.
func warpFallbackCandidates(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"/usr/local/bin/warp-cli", "/opt/homebrew/bin/warp-cli"}
	case "linux":
		return []string{"/usr/bin/warp-cli", "/usr/local/bin/warp-cli", "/bin/warp-cli"}
	case "windows":
		var candidates []string
		for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
				candidates = append(candidates, filepath.Join(base, "Cloudflare", "Cloudflare WARP", "warp-cli.exe"))
			}
		}
		if len(candidates) == 0 {
			candidates = append(candidates, `C:\Program Files\Cloudflare\Cloudflare WARP\warp-cli.exe`)
		}
		return candidates
	default:
		return nil
	}
}

// warpLookPath locates warp-cli on PATH (with OS-specific fallbacks for
// launchd, systemd, and Task Scheduler), overrideable in tests.
var warpLookPath = func(file string) (string, error) {
	if path, err := exec.LookPath(file); err == nil {
		return path, nil
	}
	if file == "warp-cli" {
		for _, candidate := range warpFallbackCandidates(runtime.GOOS) {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

// reconnectWarpFunc reconnects WARP via -warp mode, overrideable in tests.
var reconnectWarpFunc = FixAndConnectWarp

// Timing knobs for disconnectWarpForLogin, overrideable in tests.
var (
	warpDisconnectPollInterval = 200 * time.Millisecond
	warpDisconnectTimeout      = 3 * time.Second
	warpDisconnectSettleDelay  = 400 * time.Millisecond
)

// Timing knobs for progressive WARP endpoint rotation, overrideable in tests.
var (
	warpConnectInitialTimeout = 3 * time.Second
	warpConnectTimeoutStep    = 500 * time.Millisecond
	warpConnectMaxTimeout     = 8 * time.Second
	warpConnectPollInterval   = 500 * time.Millisecond
	warpSwitchCooldown        = 300 * time.Millisecond
)

// warpConnectTimeoutForAttempt returns a progressive connect wait duration
// starting fast at warpConnectInitialTimeout and stepping up by
// warpConnectTimeoutStep on each switch up to warpConnectMaxTimeout.
func warpConnectTimeoutForAttempt(switchIndex int) time.Duration {
	if switchIndex < 0 {
		switchIndex = 0
	}
	timeout := warpConnectInitialTimeout + time.Duration(switchIndex)*warpConnectTimeoutStep
	if timeout > warpConnectMaxTimeout {
		return warpConnectMaxTimeout
	}
	return timeout
}

type warpConnectionState int

const (
	warpStateUnknown warpConnectionState = iota
	warpStateDisconnected
	warpStateConnecting
	warpStateConnected
)

func (s warpConnectionState) String() string {
	switch s {
	case warpStateDisconnected:
		return "disconnected"
	case warpStateConnecting:
		return "connecting"
	case warpStateConnected:
		return "connected"
	default:
		return "unknown"
	}
}

func (s warpConnectionState) isActive() bool {
	return s == warpStateConnected || s == warpStateConnecting
}

// parseWarpStatus interprets `warp-cli status` output into a connection state.
// It inspects the "Status update:" line first so words in "Reason:" lines
// or "Disconnected" never false-match "Connected".
func parseWarpStatus(output string) warpConnectionState {
	classifyValue := func(val string) warpConnectionState {
		val = strings.ToLower(strings.TrimSpace(val))
		switch {
		case val == "":
			return warpStateUnknown
		case strings.HasPrefix(val, "disconnected"),
			strings.HasPrefix(val, "disconnecting"),
			strings.HasPrefix(val, "registration missing"):
			return warpStateDisconnected
		case strings.HasPrefix(val, "connecting"),
			strings.HasPrefix(val, "reconnecting"),
			strings.HasPrefix(val, "unable"):
			return warpStateConnecting
		case strings.HasPrefix(val, "connected"):
			return warpStateConnected
		default:
			return warpStateUnknown
		}
	}

	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "status update:") || strings.HasPrefix(lower, "status:") {
			if idx := strings.Index(trimmed, ":"); idx != -1 {
				if st := classifyValue(trimmed[idx+1:]); st != warpStateUnknown {
					return st
				}
			}
		}
	}

	lowerAll := strings.ToLower(output)
	if strings.Contains(lowerAll, "error:") {
		return warpStateUnknown
	}
	switch {
	case strings.Contains(lowerAll, "disconnected"), strings.Contains(lowerAll, "disconnecting"):
		return warpStateDisconnected
	case strings.Contains(lowerAll, "connecting"), strings.Contains(lowerAll, "reconnecting"), strings.Contains(lowerAll, "unable to connect"):
		return warpStateConnecting
	case strings.Contains(lowerAll, "connected"):
		return warpStateConnected
	default:
		return warpStateUnknown
	}
}

func warpCLIExists() bool {
	_, err := warpLookPath("warp-cli")
	return err == nil
}

func getWarpStatus() (warpConnectionState, bool) {
	if !warpCLIExists() {
		return warpStateUnknown, false
	}
	out, err := cmdRunner("warp-cli", "status")
	if err != nil {
		return warpStateUnknown, true
	}
	return parseWarpStatus(string(out)), true
}

func isWarpActive() bool {
	state, installed := getWarpStatus()
	return installed && state.isActive()
}

// disconnectWarpForLogin checks whether warp-cli is installed and currently
// connected or trying to connect. If so, it disconnects WARP (preserving
// warp_state.json for later restoration), waits for routing/DNS to settle,
// invalidates the Fortinet detection cache, and returns true.
func disconnectWarpForLogin(quiet bool) bool {
	state, installed := getWarpStatus()
	if !installed || !state.isActive() {
		return false
	}

	logf("\033[33m[WARP]\033[0m   Cloudflare WARP is %s; disconnecting before Fortinet login...", state.String())
	if out, err := cmdRunner("warp-cli", "disconnect"); err != nil {
		logf("\033[33m[WARN]\033[0m   warp-cli disconnect returned error: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	deadline := time.Now().Add(warpDisconnectTimeout)
	for time.Now().Before(deadline) {
		cur, ok := getWarpStatus()
		if !ok || cur == warpStateDisconnected {
			break
		}
		if warpDisconnectPollInterval > 0 {
			time.Sleep(warpDisconnectPollInterval)
		}
	}
	if warpDisconnectSettleDelay > 0 {
		time.Sleep(warpDisconnectSettleDelay)
	}

	InvalidateDetectionCache()
	return true
}

// warpState records WARP settings modified by forti so -warp-disconnect
// and -uninstall can restore the user's prior configuration.
type warpState struct {
	ConnectivityCheckWasEnabled bool `json:"connectivity_check_was_enabled"`
	ProtocolChangedToWireGuard  bool `json:"protocol_changed_to_wireguard"`
}

func warpStateFilePath() string {
	return filepath.Join(getAppDir(), "warp_state.json")
}

func loadWarpState() warpState {
	var s warpState
	data, err := os.ReadFile(warpStateFilePath())
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	return s
}

func saveWarpState(s warpState) {
	if data, err := json.Marshal(s); err == nil {
		_ = os.WriteFile(warpStateFilePath(), data, 0o600)
	}
}

func clearWarpState() {
	_ = os.Remove(warpStateFilePath())
}

// Officially documented Cloudflare WARP WireGuard IPv4 ingress pools:
// - 162.159.192.0/24: Consumer WARP (1.1.1.1 with WARP)
// - 162.159.193.0/24: Cloudflare One / Zero Trust WARP (WireGuard)
var warpAnycastIPs = []string{
	"162.159.192.1",
	"162.159.192.2",
	"162.159.192.3",
	"162.159.193.1",
	"162.159.193.2",
	"162.159.193.3",
}

// Officially documented Cloudflare WARP WireGuard UDP ports.
// 500 & 4500 are IPsec fallback ports (often whitelisted on enterprise firewalls),
// 1701 is the L2TP fallback port, and 2408 is the default WireGuard port.
var warpPorts = []string{
	"500",
	"4500",
	"1701",
	"2408",
}

var highPriorityWARPEndpoints = []string{
	"162.159.192.1:500",
	"162.159.192.1:4500",
	"162.159.193.1:500",
	"162.159.193.1:4500",
	"162.159.192.1:1701",
	"162.159.193.1:1701",
}

func generateCandidateEndpoints() []string {
	totalCapacity := len(highPriorityWARPEndpoints) + len(warpAnycastIPs)*len(warpPorts)
	candidates := make([]string, 0, totalCapacity)
	candidates = append(candidates, highPriorityWARPEndpoints...)

	highPrioritySet := make(map[string]struct{}, len(highPriorityWARPEndpoints))
	for _, ep := range highPriorityWARPEndpoints {
		highPrioritySet[ep] = struct{}{}
	}

	pool := make([]string, 0, len(warpAnycastIPs)*len(warpPorts))
	for _, ip := range warpAnycastIPs {
		for _, port := range warpPorts {
			ep := ip + ":" + port
			if _, exists := highPrioritySet[ep]; !exists {
				pool = append(pool, ep)
			}
		}
	}

	rand.Shuffle(len(pool), func(i, j int) {
		pool[i], pool[j] = pool[j], pool[i]
	})

	candidates = append(candidates, pool...)
	return candidates
}

type connectivityProbe struct {
	url          string
	expectedCode int
	expectedBody string // if non-empty, trimmed response body must match case-insensitively
}

var warpConnectivityProbes = []connectivityProbe{
	// Probe 1: Direct IP query to Cloudflare trace (bypasses DNS issues)
	{url: "https://1.1.1.1/cdn-cgi/trace", expectedCode: http.StatusOK},
	// Probe 2: Standard HTTP connectivity check (verify body so captive portal 200s don't false-positive)
	{url: "http://detectportal.firefox.com/success.txt", expectedCode: http.StatusOK, expectedBody: "success"},
	// Probe 3: Cloudflare generate 204
	{url: "https://cp.cloudflare.com/generate_204", expectedCode: http.StatusNoContent},
}

// testInternetConnectivity verifies live outbound HTTP reachability through the tunnel.
// Probes run concurrently with a shared timeout so the first valid response wins and
// blackholed endpoints fail within a single timeout window rather than N*timeout.
func testInternetConnectivity(timeout time.Duration) bool {
	if len(warpConnectivityProbes) == 0 {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DisableKeepAlives: true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	results := make(chan bool, len(warpConnectivityProbes))
	for _, p := range warpConnectivityProbes {
		probe := p
		go func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe.url, nil)
			if err != nil {
				results <- false
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				results <- false
				return
			}
			var body []byte
			if probe.expectedBody != "" {
				body, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
			}
			_ = resp.Body.Close()

			if resp.StatusCode != probe.expectedCode {
				results <- false
				return
			}
			if probe.expectedBody != "" && !strings.EqualFold(strings.TrimSpace(string(body)), probe.expectedBody) {
				results <- false
				return
			}
			results <- true
		}()
	}

	for range warpConnectivityProbes {
		if <-results {
			return true
		}
	}

	return false
}

// CycleWiFi turns Wi-Fi off and back on across macOS, Linux, and Windows to renew DHCP and reset firewall state.
func CycleWiFi() bool {
	switch runtime.GOOS {
	case "darwin":
		return cycleWiFiDarwin()
	case "linux":
		return cycleWiFiLinux()
	case "windows":
		return cycleWiFiWindows()
	default:
		return false
	}
}

func cycleWiFiDarwin() bool {
	wifiDevice := "en0"
	out, err := exec.Command("networksetup", "-listallhardwareports").Output()
	if err == nil {
		lines := strings.Split(string(out), "\n")
		for i, line := range lines {
			if strings.Contains(line, "Wi-Fi") || strings.Contains(line, "AirPort") {
				if i+1 < len(lines) && strings.Contains(lines[i+1], "Device:") {
					parts := strings.Fields(lines[i+1])
					if len(parts) >= 2 {
						wifiDevice = parts[1]
					}
					break
				}
			}
		}
	}

	if err := exec.Command("networksetup", "-setairportpower", wifiDevice, "off").Run(); err != nil {
		return false
	}
	time.Sleep(2 * time.Second)
	return exec.Command("networksetup", "-setairportpower", wifiDevice, "on").Run() == nil
}

func cycleWiFiLinux() bool {
	if _, err := exec.LookPath("nmcli"); err == nil {
		if exec.Command("nmcli", "radio", "wifi", "off").Run() == nil {
			time.Sleep(2 * time.Second)
			return exec.Command("nmcli", "radio", "wifi", "on").Run() == nil
		}
	}
	if _, err := exec.LookPath("rfkill"); err == nil {
		if exec.Command("rfkill", "block", "wifi").Run() == nil {
			time.Sleep(2 * time.Second)
			return exec.Command("rfkill", "unblock", "wifi").Run() == nil
		}
	}
	return false
}

func cycleWiFiWindows() bool {
	psScript := `Get-NetAdapter -Name *Wi-Fi* | Disable-NetAdapter -Confirm:$false; Start-Sleep -Seconds 2; Get-NetAdapter -Name *Wi-Fi* | Enable-NetAdapter -Confirm:$false`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	if cmd.Run() == nil {
		return true
	}
	_ = exec.Command("netsh", "interface", "set", "interface", "Wi-Fi", "disable").Run()
	time.Sleep(2 * time.Second)
	return exec.Command("netsh", "interface", "set", "interface", "Wi-Fi", "enable").Run() == nil
}

func recoverViaWiFiCycle() bool {
	logf("\033[33m[WARN]\033[0m   WARP tunnel connected but internet traffic is blackholed by FortiGate.")
	logf("\033[36m[ACTION]\033[0m Automatically restarting Wi-Fi to renew DHCP lease and reset firewall session table...")

	_, _ = cmdRunner("warp-cli", "disconnect")
	time.Sleep(500 * time.Millisecond)

	if !cycleWiFiFunc() {
		resetWarpSettings()
		logf("\033[33m[INFO]\033[0m   Could not toggle Wi-Fi automatically (permission or OS restriction).")
		logf("         Default WARP settings have been restored. Please toggle Wi-Fi OFF and ON in system settings,")
		logf("         then re-run 'forti' and 'forti warp'.")
		return false
	}

	logf("\033[32m[OK]\033[0m     Wi-Fi restarted. Waiting 6s for network association & DHCP lease...")
	time.Sleep(6 * time.Second)

	// Re-authenticate with Fortinet captive portal if on campus
	InvalidateDetectionCache()
	det := DetectFortinetNetwork()
	if det.IsFortinetNetwork && !det.InternetConnected {
		logf("\033[34m[AUTH]\033[0m   Re-authenticating with Fortinet captive portal...")
		if username == "" || password == "" {
			initCredentials("", "")
		}
		if !loginPortal(false, false) {
			logf("\033[33m[WARN]\033[0m   Portal login pending. Retrying in 2s...")
			time.Sleep(2 * time.Second)
			_ = loginPortal(false, false)
		}
	}

	recoveryEndpoints := []string{"162.159.192.1:500", "162.159.192.1:4500", "162.159.193.1:500"}
	logf("\033[36m[WARP]\033[0m   Retrying Cloudflare WARP with fresh IP and clean session table...")
	for _, ep := range recoveryEndpoints {
		_, _ = cmdRunner("warp-cli", "tunnel", "endpoint", "set", ep)
		_, _ = cmdRunner("warp-cli", "connect")

		for attempt := 0; attempt < 8; attempt++ {
			time.Sleep(800 * time.Millisecond)
			chk, _ := cmdRunner("warp-cli", "status")
			if parseWarpStatus(string(chk)) == warpStateConnected {
				if testInternetConnectivity(3 * time.Second) {
					logf("\033[32m[OK]\033[0m     Success! Reconnected to Cloudflare WARP via %s (Internet verified active)", ep)
					return true
				}
			}
		}
		_, _ = cmdRunner("warp-cli", "disconnect")
	}

	resetWarpSettings()
	logf("\033[31m[FAIL]\033[0m   Unable to restore WARP connection. Tunnel disconnected and settings restored.")
	return false
}

// isConnectivityCheckDisabled inspects warp-cli settings output to determine
// whether internal connectivity checks are currently disabled.
func isConnectivityCheckDisabled(output string) (disabled bool, found bool) {
	for _, line := range strings.Split(output, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		// Remove quotes and commas so JSON/YAML/text formats parse uniformly
		clean := strings.ReplaceAll(lower, "\"", "")
		clean = strings.ReplaceAll(clean, ",", "")

		if strings.Contains(clean, "connectivity check") || strings.Contains(clean, "connectivity_check") || strings.Contains(clean, "connectivity-check") {
			// Explicit disabled settings (disabled: true, : disabled)
			if strings.Contains(clean, "disabled: true") || strings.Contains(clean, "disabled:true") ||
				strings.Contains(clean, ": disabled") || strings.Contains(clean, "= disabled") {
				return true, true
			}
			// Explicit enabled settings (disabled: false, : enabled)
			if strings.Contains(clean, "disabled: false") || strings.Contains(clean, "disabled:false") ||
				strings.Contains(clean, ": enabled") || strings.Contains(clean, "= enabled") {
				return false, true
			}
			// Fallback indicators
			if strings.Contains(clean, ": false") || strings.Contains(clean, "= false") {
				return false, true
			}
			if strings.Contains(clean, ": true") || strings.Contains(clean, "= true") {
				return true, true
			}
		}
	}
	return false, false
}

// ensureWarpConnectivityCheckDisabled checks whether warp-cli debug connectivity-check
// is disabled. If not disabled, it explicitly executes the disable command.
func ensureWarpConnectivityCheckDisabled() bool {
	out, err := cmdRunner("warp-cli", "settings", "list")
	outputStr := string(out)

	if err == nil {
		if disabled, found := isConnectivityCheckDisabled(outputStr); found && disabled {
			logf("\033[32m[OK]\033[0m     WARP internal connectivity check is already disabled.")
			return true
		}
	}

	logf("\033[36m[WARP]\033[0m   WARP internal connectivity check is not disabled. Disabling...")
	disOut, disErr := cmdRunner("warp-cli", "debug", "connectivity-check", "disable")
	if disErr != nil {
		logf("\033[33m[WARN]\033[0m   Failed to disable WARP connectivity check: %v (%s)", disErr, strings.TrimSpace(string(disOut)))
		return false
	}
	state := loadWarpState()
	state.ConnectivityCheckWasEnabled = true
	saveWarpState(state)
	logf("\033[32m[OK]\033[0m     WARP internal connectivity check disabled successfully.")
	return true
}

// isWarpProtocolWireGuard inspects warp-cli settings output to determine
// whether the tunnel protocol is currently configured to WireGuard.
func isWarpProtocolWireGuard(output string) (isWireGuard bool, found bool) {
	for _, line := range strings.Split(output, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		clean := strings.ReplaceAll(lower, "\"", "")
		clean = strings.ReplaceAll(clean, ",", "")

		if strings.Contains(clean, "tunnel protocol") || strings.Contains(clean, "tunnel_protocol") || strings.Contains(clean, "tunnel-protocol") {
			sep := strings.LastIndexAny(clean, ":=")
			if sep == -1 {
				continue
			}
			val := strings.TrimSpace(clean[sep+1:])
			if strings.Contains(val, "wireguard") {
				return true, true
			}
			if val != "" {
				return false, true
			}
		}
	}
	return false, false
}

// ensureWarpWireGuardProtocol checks whether WARP is already using WireGuard.
// If not, it switches the protocol to WireGuard and records the change so
// resetWarpSettings can restore it later without clobbering a pre-existing
// user WireGuard preference.
func ensureWarpWireGuardProtocol() bool {
	out, err := cmdRunner("warp-cli", "settings", "list")
	if err == nil {
		if isWG, found := isWarpProtocolWireGuard(string(out)); found && isWG {
			logf("\033[32m[OK]\033[0m     WARP tunnel protocol is already set to WireGuard.")
			return true
		}
	}

	logf("\033[36m[WARP]\033[0m   Setting WARP tunnel protocol to WireGuard...")
	setOut, setErr := cmdRunner("warp-cli", "tunnel", "protocol", "set", "WireGuard")
	if setErr != nil {
		logf("\033[33m[WARN]\033[0m   Failed to set WARP tunnel protocol to WireGuard: %v (%s)", setErr, strings.TrimSpace(string(setOut)))
		return false
	}
	state := loadWarpState()
	state.ProtocolChangedToWireGuard = true
	saveWarpState(state)
	logf("\033[32m[OK]\033[0m     WARP tunnel protocol set to WireGuard successfully.")
	return true
}

// resetWarpSettings undoes the endpoint, protocol, and connectivity-check
// overrides applied by FixAndConnectWarp so WARP behaves normally off campus.
func resetWarpSettings() {
	_, _ = cmdRunner("warp-cli", "tunnel", "endpoint", "reset")
	state := loadWarpState()
	if state.ProtocolChangedToWireGuard {
		_, _ = cmdRunner("warp-cli", "tunnel", "protocol", "reset")
	}
	if state.ConnectivityCheckWasEnabled {
		_, _ = cmdRunner("warp-cli", "debug", "connectivity-check", "enable")
	}
	if state.ProtocolChangedToWireGuard || state.ConnectivityCheckWasEnabled {
		clearWarpState()
	}
}

// FixAndConnectWarp systematically finds a responsive Cloudflare endpoint across Anycast pools:
// 1. Detects Fortinet captive portal / gateway presence
// 2. Verifies warp-cli presence and configures WireGuard mode
// 3. Automatically probes and rotates across Anycast IPs and VPN ports
// 4. Verifies real outbound internet connectivity (not just tunnel status)
// 5. Automatically toggles Wi-Fi to refresh DHCP and clear firewall blackholes if traffic stalls
func FixAndConnectWarp() bool {
	// Step 1: Verify warp-cli presence
	if !warpCLIExists() {
		logf("\033[31m[FAIL]\033[0m   warp-cli not found in system PATH. Please install Cloudflare WARP.")
		return false
	}

	// Step 2: Check existing WARP state first.
	// If already connected with live internet, keep the healthy tunnel.
	// If connected (stalled) or trying to connect, disconnect FIRST so any
	// Fortinet captive portal detection / login is not blocked by WARP.
	if curState, _ := getWarpStatus(); curState == warpStateConnected {
		ensureWarpConnectivityCheckDisabled()
		ensureWarpWireGuardProtocol()
		logf("  Checking existing WARP connection health...")
		if testInternetConnectivity(3 * time.Second) {
			logf("\033[32m[OK]\033[0m     WARP is already connected and internet is fully reachable!")
			return true
		}
		logf("\033[33m[WARN]\033[0m   WARP is connected but internet traffic is stalled. Disconnecting before checking network...")
		disconnectWarpForLogin(false)
	} else if curState.isActive() {
		disconnectWarpForLogin(false)
	}

	// Step 3: Detect if user is connected to Fortinet network and authenticate if needed
	logf("\033[36m[DETECT]\033[0m Checking network environment and Fortinet presence...")
	InvalidateDetectionCache()
	det := DetectFortinetNetwork()
	if det.IsFortinetNetwork {
		info := ""
		if det.DeviceSerialNumber != "" {
			info = fmt.Sprintf(" (Device ID: %s, Gateway: %s)", det.DeviceSerialNumber, det.GatewayIP)
		} else if det.GatewayIP != "" {
			info = fmt.Sprintf(" (Gateway: %s)", det.GatewayIP)
		}
		logf("\033[32m[OK]\033[0m     Fortinet network detected%s", info)

		// Check if captive portal requires authentication
		if !det.InternetConnected {
			logf("\033[33m[AUTH]\033[0m   Captive portal is not authenticated yet. Logging in...")
			if username == "" || password == "" {
				initCredentials("", "")
			}
			if !loginPortal(false, false) {
				logf("\033[31m[FAIL]\033[0m   Could not authenticate with Fortinet captive portal. Run 'forti' first.")
				return false
			}
			logf("\033[32m[OK]\033[0m     Captive portal authenticated successfully.")
		}
	} else {
		logf("\033[33m[WARN]\033[0m   No Fortinet gateway signature detected on this network.")
		logf("         (WARP auto-rotation is specifically optimized for evading Fortinet firewall restrictions).")
	}

	ensureWarpConnectivityCheckDisabled()
	ensureWarpWireGuardProtocol()

	logf("\033[36m[WARP]\033[0m   Initializing intelligent Cloudflare WARP auto-rotation...")
	endpoints := generateCandidateEndpoints()
	logf("  Generated %d candidate endpoint combinations across %d Anycast IP pools (budget: %s)", len(endpoints), len(warpAnycastIPs), warpRotationBudget)

	// Step 4: Rotate through candidates within the time budget
	deadline := time.Now().Add(warpRotationBudget)
	for i, ep := range endpoints {
		if time.Now().After(deadline) {
			logf("\033[33m[WARN]\033[0m   Rotation time budget (%s) reached after testing %d endpoints.", warpRotationBudget, i)
			break
		}

		connectTimeout := warpConnectTimeoutForAttempt(i)
		logf("\033[34m[WARP]\033[0m   Testing endpoint [%d/%d]: %s (wait: %s)...", i+1, len(endpoints), ep, connectTimeout)
		if i > 0 {
			_, _ = cmdRunner("warp-cli", "disconnect")
			if warpSwitchCooldown > 0 {
				time.Sleep(warpSwitchCooldown)
			}
		}

		_, _ = cmdRunner("warp-cli", "tunnel", "endpoint", "set", ep)
		_, _ = cmdRunner("warp-cli", "connect")

		connected := false
		pollInterval := warpConnectPollInterval
		if pollInterval <= 0 {
			pollInterval = 500 * time.Millisecond
		}
		maxAttempts := int(connectTimeout / pollInterval)
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		zeroByteGraceAttempt := (maxAttempts * 3) / 5
		if zeroByteGraceAttempt < 1 {
			zeroByteGraceAttempt = 1
		}
		for attempt := 0; attempt < maxAttempts; attempt++ {
			time.Sleep(pollInterval)
			chk, _ := cmdRunner("warp-cli", "status")
			chkStr := string(chk)

			if parseWarpStatus(chkStr) == warpStateConnected {
				statsOut, _ := cmdRunner("warp-cli", "tunnel", "stats")
				statsStr := string(statsOut)
				if !strings.Contains(statsStr, "Received: 0B") || attempt >= zeroByteGraceAttempt {
					connected = true
					break
				}
			}
		}

		if connected {
			logf("  Verifying internet reachability through %s...", ep)
			if testInternetConnectivity(3 * time.Second) {
				logf("\033[32m[OK]\033[0m     Success! Connected to Cloudflare WARP via %s (Internet verified active)", ep)
				return true
			}
			logf("\033[33m[WARN]\033[0m   Endpoint %s connected to tunnel but internet is unreachable (UDP blackholed).", ep)
		} else {
			logf("\033[33m[WARN]\033[0m   Endpoint %s timed out. Trying next candidate...", ep)
		}
	}

	// Step 5: Tunnel key rotation attempt
	logf("\033[34m[WARP]\033[0m   Rotating tunnel cryptographic keys...")
	_, _ = cmdRunner("warp-cli", "tunnel", "rotate-keys")
	_, _ = cmdRunner("warp-cli", "tunnel", "endpoint", "set", "162.159.192.1:500")
	_, _ = cmdRunner("warp-cli", "connect")

	time.Sleep(2 * time.Second)
	finalChk, _ := cmdRunner("warp-cli", "status")
	if parseWarpStatus(string(finalChk)) == warpStateConnected {
		if testInternetConnectivity(3 * time.Second) {
			logf("\033[32m[OK]\033[0m     Connected after tunnel key rotation (Internet verified active)!")
			return true
		}
	}

	// Step 6: If all endpoints fail or internet is unreachable, trigger Wi-Fi toggle recovery
	return recoverViaWiFiCycle()
}

// DisconnectWarp disconnects WARP cleanly and restores WARP settings modified by -warp.
func DisconnectWarp() bool {
	logf("\033[34m[WARP]\033[0m   Disconnecting Cloudflare WARP...")
	out, err := cmdRunner("warp-cli", "disconnect")
	if err != nil {
		logf("\033[31m[FAIL]\033[0m   Failed to disconnect: %s", string(out))
		return false
	}
	resetWarpSettings()
	logf("\033[32m[OK]\033[0m     Cloudflare WARP disconnected and default WARP settings restored.")
	return true
}
