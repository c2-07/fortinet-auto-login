package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCandidateEndpoints(t *testing.T) {
	endpoints := generateCandidateEndpoints()
	wantTotal := len(warpAnycastIPs) * len(warpPorts)
	if len(endpoints) != wantTotal {
		t.Fatalf("expected %d endpoints, got %d", wantTotal, len(endpoints))
	}

	seen := make(map[string]bool)
	for _, ep := range endpoints {
		if seen[ep] {
			t.Errorf("duplicate endpoint found: %s", ep)
		}
		seen[ep] = true
	}

	// Verify top candidates
	hasTopCandidate := false
	for _, ep := range endpoints[:6] {
		if ep == "162.159.192.1:500" || ep == "162.159.192.1:4500" {
			hasTopCandidate = true
			break
		}
	}
	if !hasTopCandidate {
		t.Errorf("expected high priority endpoints in first candidates")
	}
}

func TestWarpPoolCounts(t *testing.T) {
	if len(warpAnycastIPs) != 6 {
		t.Errorf("expected 6 official WireGuard anycast IPs, got %d", len(warpAnycastIPs))
	}
	if len(warpPorts) != 4 {
		t.Errorf("expected 4 official WireGuard ports, got %d", len(warpPorts))
	}
}

func TestIsConnectivityCheckDisabled(t *testing.T) {
	tests := []struct {
		name         string
		output       string
		wantDisabled bool
		wantFound    bool
	}{
		{
			name:         "plain text already disabled",
			output:       "Mode: Warp\n(user set) Connectivity Checks Disabled: true\nTunnel Protocol: WireGuard",
			wantDisabled: true,
			wantFound:    true,
		},
		{
			name:         "plain text enabled",
			output:       "Mode: Warp\nConnectivity Checks Disabled: false\nTunnel Protocol: WireGuard",
			wantDisabled: false,
			wantFound:    true,
		},
		{
			name:         "json format disabled",
			output:       "{\n  \"mode\": \"warp\",\n  \"connectivity_checks_disabled\": true\n}",
			wantDisabled: true,
			wantFound:    true,
		},
		{
			name:         "json format enabled",
			output:       "{\n  \"mode\": \"warp\",\n  \"connectivity_checks_disabled\": false\n}",
			wantDisabled: false,
			wantFound:    true,
		},
		{
			name:         "colon format disabled",
			output:       "Connectivity checks: disabled",
			wantDisabled: true,
			wantFound:    true,
		},
		{
			name:         "colon format enabled",
			output:       "Connectivity checks: enabled",
			wantDisabled: false,
			wantFound:    true,
		},
		{
			name:         "unrelated output",
			output:       "Error: daemon not running",
			wantDisabled: false,
			wantFound:    false,
		},
		{
			name:         "empty output",
			output:       "",
			wantDisabled: false,
			wantFound:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotDisabled, gotFound := isConnectivityCheckDisabled(tt.output)
			if gotDisabled != tt.wantDisabled || gotFound != tt.wantFound {
				t.Errorf("isConnectivityCheckDisabled() = (disabled: %v, found: %v), want (disabled: %v, found: %v)",
					gotDisabled, gotFound, tt.wantDisabled, tt.wantFound)
			}
		})
	}
}

func TestEnsureWarpConnectivityCheckDisabled(t *testing.T) {
	origRunner := cmdRunner
	defer func() { cmdRunner = origRunner }()

	t.Run("already disabled skips command execution", func(t *testing.T) {
		var executedCommands []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			executedCommands = append(executedCommands, cmdStr)
			if cmdStr == "warp-cli settings list" {
				return []byte("Connectivity Checks Disabled: true"), nil
			}
			return []byte("Success"), nil
		}

		ok := ensureWarpConnectivityCheckDisabled()
		if !ok {
			t.Errorf("expected ensureWarpConnectivityCheckDisabled to return true")
		}
		if len(executedCommands) != 1 || executedCommands[0] != "warp-cli settings list" {
			t.Errorf("expected only 'warp-cli settings list' to be called, got %v", executedCommands)
		}
	})

	t.Run("enabled triggers disable command", func(t *testing.T) {
		var executedCommands []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			executedCommands = append(executedCommands, cmdStr)
			if cmdStr == "warp-cli settings list" {
				return []byte("Connectivity Checks Disabled: false"), nil
			}
			return []byte("Success"), nil
		}

		ok := ensureWarpConnectivityCheckDisabled()
		if !ok {
			t.Errorf("expected ensureWarpConnectivityCheckDisabled to return true")
		}
		if len(executedCommands) != 2 {
			t.Fatalf("expected 2 commands, got %v", executedCommands)
		}
		if executedCommands[1] != "warp-cli debug connectivity-check disable" {
			t.Errorf("expected disable command, got %s", executedCommands[1])
		}
	})

	t.Run("disable failure logs warning and returns false", func(t *testing.T) {
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			if cmdStr == "warp-cli settings list" {
				return []byte("Connectivity Checks Disabled: false"), nil
			}
			return []byte("Failed to connect to daemon"), fmt.Errorf("exit status 1")
		}

		ok := ensureWarpConnectivityCheckDisabled()
		if ok {
			t.Errorf("expected ensureWarpConnectivityCheckDisabled to return false when disable command fails")
		}
	})
}

func TestIsWarpProtocolWireGuard(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		wantIsWG  bool
		wantFound bool
	}{
		{
			name:      "consumer overrides WireGuard",
			output:    "(consumer overrides)\tWARP tunnel protocol: WireGuard\n(not set)\tMASQUE Protocol Settings:\n  HTTP Version: MASQUE (HTTP/3 with HTTP/2 fallback)",
			wantIsWG:  true,
			wantFound: true,
		},
		{
			name:      "default MASQUE",
			output:    "(default)\tWARP tunnel protocol: MASQUE\n(user set)\tConnectivity Checks Disabled: true",
			wantIsWG:  false,
			wantFound: true,
		},
		{
			name:      "json format WireGuard",
			output:    "{\n  \"tunnel_protocol\": \"WireGuard\"\n}",
			wantIsWG:  true,
			wantFound: true,
		},
		{
			name:      "unrelated output",
			output:    "Error: daemon not running",
			wantIsWG:  false,
			wantFound: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotIsWG, gotFound := isWarpProtocolWireGuard(tt.output)
			if gotIsWG != tt.wantIsWG || gotFound != tt.wantFound {
				t.Errorf("isWarpProtocolWireGuard() = (isWG: %v, found: %v), want (isWG: %v, found: %v)",
					gotIsWG, gotFound, tt.wantIsWG, tt.wantFound)
			}
		})
	}
}

func TestEnsureWarpWireGuardProtocol(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	origRunner := cmdRunner
	defer func() { cmdRunner = origRunner }()

	t.Run("already WireGuard skips set and does not mark state", func(t *testing.T) {
		clearWarpState()
		var executed []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			executed = append(executed, cmdStr)
			if cmdStr == "warp-cli settings list" {
				return []byte("(consumer overrides)\tWARP tunnel protocol: WireGuard"), nil
			}
			return []byte("Success"), nil
		}

		if !ensureWarpWireGuardProtocol() {
			t.Errorf("expected ensureWarpWireGuardProtocol to return true")
		}
		if len(executed) != 1 || executed[0] != "warp-cli settings list" {
			t.Errorf("expected only settings list, got %v", executed)
		}
		if loadWarpState().ProtocolChangedToWireGuard {
			t.Errorf("expected ProtocolChangedToWireGuard=false when already WireGuard")
		}
	})

	t.Run("MASQUE triggers set WireGuard and records state", func(t *testing.T) {
		clearWarpState()
		var executed []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			executed = append(executed, cmdStr)
			if cmdStr == "warp-cli settings list" {
				return []byte("(default)\tWARP tunnel protocol: MASQUE"), nil
			}
			return []byte("Success"), nil
		}

		if !ensureWarpWireGuardProtocol() {
			t.Errorf("expected ensureWarpWireGuardProtocol to return true")
		}
		if len(executed) != 2 || executed[1] != "warp-cli tunnel protocol set WireGuard" {
			t.Errorf("expected set WireGuard command, got %v", executed)
		}
		if !loadWarpState().ProtocolChangedToWireGuard {
			t.Errorf("expected ProtocolChangedToWireGuard=true after switching")
		}
	})

	t.Run("set failure returns false and does not mark state", func(t *testing.T) {
		clearWarpState()
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			if cmdStr == "warp-cli settings list" {
				return []byte("(default)\tWARP tunnel protocol: MASQUE"), nil
			}
			return []byte("daemon error"), fmt.Errorf("exit status 1")
		}

		if ensureWarpWireGuardProtocol() {
			t.Errorf("expected ensureWarpWireGuardProtocol to return false on error")
		}
		if loadWarpState().ProtocolChangedToWireGuard {
			t.Errorf("expected ProtocolChangedToWireGuard=false on failure")
		}
	})
}

func TestParseWarpStatus(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   warpConnectionState
	}{
		{
			name:   "connected with healthy network",
			output: "Status update: Connected\nNetwork: healthy\n",
			want:   warpStateConnected,
		},
		{
			name:   "connecting with happy eyeballs reason",
			output: "Status update: Connecting\nReason: Performing happy eyeballs\n",
			want:   warpStateConnecting,
		},
		{
			name:   "unable to connect while trying",
			output: "Status update: Unable\nReason: Connectivity check failed\n",
			want:   warpStateConnecting,
		},
		{
			name:   "unable to connect full phrasing",
			output: "Status update: Unable to connect\nReason: DNS lookup failed\n",
			want:   warpStateConnecting,
		},
		{
			name:   "disconnected",
			output: "Status update: Disconnected\nReason: Manual\n",
			want:   warpStateDisconnected,
		},
		{
			name:   "disconnecting",
			output: "Status update: Disconnecting\n",
			want:   warpStateDisconnected,
		},
		{
			name:   "registration missing",
			output: "Status update: Registration Missing\n",
			want:   warpStateDisconnected,
		},
		{
			name:   "daemon error",
			output: "Error: Unable to connect to CloudflareWARP daemon\n",
			want:   warpStateUnknown,
		},
		{
			name:   "empty output",
			output: "",
			want:   warpStateUnknown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseWarpStatus(tt.output)
			if got != tt.want {
				t.Errorf("parseWarpStatus(%q) = %v, want %v", tt.output, got, tt.want)
			}
		})
	}
}

func TestDisconnectWarpForLogin(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	origRunner := cmdRunner
	origLookPath := warpLookPath
	origPoll := warpDisconnectPollInterval
	origTimeout := warpDisconnectTimeout
	origSettle := warpDisconnectSettleDelay
	defer func() {
		cmdRunner = origRunner
		warpLookPath = origLookPath
		warpDisconnectPollInterval = origPoll
		warpDisconnectTimeout = origTimeout
		warpDisconnectSettleDelay = origSettle
	}()

	warpDisconnectPollInterval = 1 * time.Millisecond
	warpDisconnectTimeout = 50 * time.Millisecond
	warpDisconnectSettleDelay = 0

	t.Run("missing warp-cli is a no-op", func(t *testing.T) {
		warpLookPath = func(file string) (string, error) { return "", fmt.Errorf("not found") }
		var ran []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return nil, nil
		}
		if disconnectWarpForLogin(true) {
			t.Errorf("expected false when warp-cli is not installed")
		}
		if len(ran) != 0 {
			t.Errorf("expected zero commands when warp-cli is missing, got %v", ran)
		}
	})

	t.Run("disconnected WARP does not invoke disconnect", func(t *testing.T) {
		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var ran []string
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			ran = append(ran, cmdStr)
			return []byte("Status update: Disconnected"), nil
		}
		if disconnectWarpForLogin(true) {
			t.Errorf("expected false when WARP is already disconnected")
		}
		for _, c := range ran {
			if strings.Contains(c, "disconnect") {
				t.Errorf("did not expect disconnect call, got %v", ran)
			}
		}
	})

	t.Run("connected WARP disconnects without resetting warp_state.json", func(t *testing.T) {
		saveWarpState(warpState{ConnectivityCheckWasEnabled: true, ProtocolChangedToWireGuard: true})
		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }

		var ran []string
		disconnected := false
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			ran = append(ran, cmdStr)
			if cmdStr == "warp-cli disconnect" {
				disconnected = true
				return []byte("Success"), nil
			}
			if disconnected {
				return []byte("Status update: Disconnected"), nil
			}
			return []byte("Status update: Connected\nNetwork: healthy"), nil
		}

		if !disconnectWarpForLogin(true) {
			t.Errorf("expected true when WARP was connected")
		}
		foundDisconnect := false
		for _, c := range ran {
			if c == "warp-cli disconnect" {
				foundDisconnect = true
			}
			if strings.Contains(c, "reset") || strings.Contains(c, "connectivity-check enable") {
				t.Errorf("disconnectWarpForLogin must not reset WARP settings: %v", ran)
			}
		}
		if !foundDisconnect {
			t.Errorf("expected warp-cli disconnect to be called, got %v", ran)
		}
		st := loadWarpState()
		if !st.ConnectivityCheckWasEnabled || !st.ProtocolChangedToWireGuard {
			t.Errorf("expected warp_state.json to be preserved across temporary disconnect, got %+v", st)
		}
	})

	t.Run("status command error treated as inactive", func(t *testing.T) {
		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			return []byte("Error: Unable to connect to daemon"), fmt.Errorf("exit status 1")
		}
		if isWarpActive() {
			t.Errorf("expected isWarpActive()=false when warp-cli status errors")
		}
		if disconnectWarpForLogin(true) {
			t.Errorf("expected disconnectWarpForLogin()=false when warp-cli status errors")
		}
	})
}

func TestWarpConnectTimeoutForAttempt(t *testing.T) {
	tests := []struct {
		switchIdx int
		want      time.Duration
	}{
		{-1, 3 * time.Second},
		{0, 3 * time.Second},
		{1, 3500 * time.Millisecond},
		{2, 4 * time.Second},
		{5, 5500 * time.Millisecond},
		{10, 8 * time.Second},
		{20, 8 * time.Second},
	}

	for _, tt := range tests {
		got := warpConnectTimeoutForAttempt(tt.switchIdx)
		if got != tt.want {
			t.Errorf("warpConnectTimeoutForAttempt(%d) = %v, want %v", tt.switchIdx, got, tt.want)
		}
	}
}

func TestInternetConnectivityParallel(t *testing.T) {
	origProbes := warpConnectivityProbes
	defer func() { warpConnectivityProbes = origProbes }()

	t.Run("fast probe wins while others hang", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer slowSrv.Close()

		fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer fastSrv.Close()

		warpConnectivityProbes = []connectivityProbe{
			{url: slowSrv.URL, expectedCode: http.StatusOK},
			{url: slowSrv.URL, expectedCode: http.StatusOK, expectedBody: "success"},
			{url: fastSrv.URL, expectedCode: http.StatusNoContent},
		}

		start := time.Now()
		if !testInternetConnectivity(1 * time.Second) {
			t.Fatalf("expected testInternetConnectivity to return true when fast probe succeeds")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Errorf("expected fast probe to win immediately, took %v", elapsed)
		}
	})

	t.Run("captive portal 200 body mismatch and redirect do not false-positive", func(t *testing.T) {
		portalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>Fortinet Login</html>"))
		}))
		defer portalSrv.Close()

		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://192.168.55.253:1003/fgtauth?abc", http.StatusFound)
		}))
		defer redirectSrv.Close()

		warpConnectivityProbes = []connectivityProbe{
			{url: redirectSrv.URL, expectedCode: http.StatusOK},
			{url: portalSrv.URL, expectedCode: http.StatusOK, expectedBody: "success"},
			{url: portalSrv.URL, expectedCode: http.StatusNoContent},
		}

		if testInternetConnectivity(500 * time.Millisecond) {
			t.Errorf("expected false when all probes fail status/body validation")
		}
	})

	t.Run("all hanging probes bounded by single timeout window", func(t *testing.T) {
		hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer hangSrv.Close()

		warpConnectivityProbes = []connectivityProbe{
			{url: hangSrv.URL, expectedCode: http.StatusOK},
			{url: hangSrv.URL, expectedCode: http.StatusOK, expectedBody: "success"},
			{url: hangSrv.URL, expectedCode: http.StatusNoContent},
		}

		start := time.Now()
		if testInternetConnectivity(150 * time.Millisecond) {
			t.Errorf("expected false when all probes time out")
		}
		if elapsed := time.Since(start); elapsed > 380*time.Millisecond {
			t.Errorf("expected parallel probes to time out in ~150ms (single window), took %v", elapsed)
		}
	})
}

func TestWarpFallbackCandidates(t *testing.T) {
	darwin := warpFallbackCandidates("darwin")
	if len(darwin) < 2 || darwin[0] != "/usr/local/bin/warp-cli" || darwin[1] != "/opt/homebrew/bin/warp-cli" {
		t.Errorf("unexpected darwin fallback candidates: %v", darwin)
	}

	linux := warpFallbackCandidates("linux")
	if len(linux) < 2 || linux[0] != "/usr/bin/warp-cli" || linux[1] != "/usr/local/bin/warp-cli" {
		t.Errorf("unexpected linux fallback candidates: %v", linux)
	}

	t.Setenv("ProgramFiles", `C:\Program Files`)
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", "")
	windows := warpFallbackCandidates("windows")
	if len(windows) == 0 || !strings.Contains(windows[0], "warp-cli.exe") {
		t.Errorf("unexpected windows fallback candidates: %v", windows)
	}
}
