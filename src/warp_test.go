package main

import (
	"fmt"
	"strings"
	"testing"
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
