package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// binPath holds the path to the compiled binary for integration testing.
var binPath string

func TestMain(m *testing.M) {
	// Compile the binary for testing
	dir, err := os.MkdirTemp("", "fortinet-test")
	if err != nil {
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	binName := "fortinet-auto-login"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath = filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}

	// Run the tests
	os.Exit(m.Run())
}

func TestFlags(t *testing.T) {
	fakeHome := t.TempDir()
	fakeCache := t.TempDir()

	tests := []struct {
		name       string
		args       []string
		wantStdout string
		wantStderr string
		wantExit   int
	}{
		{
			name:       "version flag",
			args:       []string{"-version"},
			wantStdout: "fortinet-auto-login dev, commit none, built at unknown",
			wantExit:   0,
		},
		{
			name:       "missing credentials requires both",
			args:       []string{"-u", "user"},
			wantStdout: "-username and -password require each other",
			wantExit:   1,
		},
		{
			name:       "help flag",
			args:       []string{"-h"},
			wantStdout: "Usage: autologin",
			wantExit:   0,
		},
		{
			name:       "service status subcommand",
			args:       []string{"-service", "status"},
			wantStdout: "Background service:",
			wantExit:   0,
		},
		{
			name:       "invalid flag exits 2",
			args:       []string{"-definitely-not-a-flag"},
			wantStderr: "flag provided but not defined",
			wantExit:   2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(binPath, tt.args...)
			cmd.Env = append(os.Environ(),
				"HOME="+fakeHome,
				"USERPROFILE="+fakeHome,
				"XDG_CACHE_HOME="+fakeCache,
			)

			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr

			err := cmd.Run()
			exitCode := 0
			if err != nil {
				if exitErr, ok := err.(*exec.ExitError); ok {
					exitCode = exitErr.ExitCode()
				} else {
					t.Fatalf("failed to run %s: %v", binPath, err)
				}
			}

			if exitCode != tt.wantExit {
				t.Errorf("got exit code %d, want %d\nStderr: %s", exitCode, tt.wantExit, stderr.String())
			}

			if tt.wantStdout != "" && !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout %q does not contain %q", stdout.String(), tt.wantStdout)
			}
			if tt.wantStderr != "" && !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestNetworkAndDaemonFlags(t *testing.T) {
	fakeHome := t.TempDir()

	// Provide fake credentials so it doesn't block on promptCredentials()
	appDir := filepath.Join(fakeHome, ".fortinet-autologin")
	os.MkdirAll(appDir, 0700)
	credPath := filepath.Join(appDir, "credentials.json")
	os.WriteFile(credPath, []byte(`{"username":"testuser","password":"testpass"}`), 0600)

	tests := []struct {
		name       string
		args       []string
		wantStdout string
		wantExit   int
		killAfter  time.Duration
	}{
		{
			name:       "logout mode fails with exit 1 when unreachable",
			args:       []string{"-logout"},
			wantStdout: "No session. Using random magic.",
			wantExit:   1,
		},
		{
			name:       "keepalive mode consolidated",
			args:       []string{"-keepalive", "-interval", "1s"},
			wantStdout: "Daemon started",
			killAfter:  500 * time.Millisecond,
		},
		{
			name:       "daemon mode",
			args:       []string{"-daemon", "-interval", "1s"},
			wantStdout: "Daemon started",
			killAfter:  500 * time.Millisecond,
		},
		{
			name:       "status mode",
			args:       []string{"-status"},
			wantStdout: "Network & Fortinet Status",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(binPath, tt.args...)
			// Point portal and check URLs at an unused local port so tests never hit a real campus gateway
			cmd.Env = append(os.Environ(),
				"HOME="+fakeHome,
				"USERPROFILE="+fakeHome,
				"FORTINET_PORTAL_HOST=127.0.0.1:1",
				"FORTINET_CHECK_URL=http://127.0.0.1:1/generate_204",
			)

			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stdout

			if tt.killAfter > 0 {
				if err := cmd.Start(); err != nil {
					t.Fatalf("failed to start %s: %v", binPath, err)
				}
				time.Sleep(tt.killAfter)
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = cmd.Wait()
			} else {
				err := cmd.Run()
				exitCode := 0
				if err != nil {
					if exitErr, ok := err.(*exec.ExitError); ok {
						exitCode = exitErr.ExitCode()
					} else {
						t.Fatalf("failed to run %s: %v", binPath, err)
					}
				}
				if exitCode != tt.wantExit {
					t.Errorf("got exit code %d, want %d\nOutput: %s", exitCode, tt.wantExit, stdout.String())
				}
			}

			if tt.wantStdout != "" && !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("output %q does not contain %q", stdout.String(), tt.wantStdout)
			}
		})
	}
}

func TestServiceMode(t *testing.T) {
	t.Run("darwin", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("Skipping macOS service install test on non-darwin platform")
		}

		fakeHome := t.TempDir()

		// The launch agent directory needs to exist in the fake home
		launchAgentsDir := filepath.Join(fakeHome, "Library", "LaunchAgents")
		err := os.MkdirAll(launchAgentsDir, 0755)
		if err != nil {
			t.Fatalf("failed to create fake LaunchAgents dir: %v", err)
		}

		// Fake credentials to bypass prompt
		appDir := filepath.Join(fakeHome, ".fortinet-autologin")
		os.MkdirAll(appDir, 0700)
		credPath := filepath.Join(appDir, "credentials.json")
		os.WriteFile(credPath, []byte(`{"username":"testuser","password":"testpass"}`), 0600)

		// Test Installation
		cmd := exec.Command(binPath, "-install")
		cmd.Env = append(os.Environ(), "HOME="+fakeHome)

		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stdout

		// launchctl load may fail with fake paths, so just verify file creation
		cmd.Run()

		plistPath := filepath.Join(launchAgentsDir, "com.fortinet.autologin.plist")
		if _, err := os.Stat(plistPath); os.IsNotExist(err) {
			t.Fatalf("LaunchAgent plist was not created at %s\nOutput: %s", plistPath, stdout.String())
		}

		content, err := os.ReadFile(plistPath)
		if err != nil {
			t.Fatalf("failed to read plist: %v", err)
		}

		if !strings.Contains(string(content), binPath) {
			t.Errorf("plist does not contain the binary path: %s", string(content))
		}
		if !strings.Contains(string(content), "-auto") {
			t.Errorf("plist does not contain the -auto flag: %s", string(content))
		}
		if !strings.Contains(string(content), "StartInterval") {
			t.Errorf("plist should contain StartInterval for the 30s session watchdog")
		}
		if !strings.Contains(string(content), "com.apple.airport.preferences.plist") {
			t.Errorf("plist should watch com.apple.airport.preferences.plist for Wi-Fi state changes")
		}

		// Test Uninstallation
		cmdUninstall := exec.Command(binPath, "-service-uninstall")
		cmdUninstall.Env = append(os.Environ(), "HOME="+fakeHome)

		var stdoutUninstall bytes.Buffer
		cmdUninstall.Stdout = &stdoutUninstall
		cmdUninstall.Stderr = &stdoutUninstall

		cmdUninstall.Run()

		if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
			t.Fatalf("LaunchAgent plist was not removed after uninstall\nOutput: %s", stdoutUninstall.String())
		}

		if !strings.Contains(stdoutUninstall.String(), "Uninstalled successfully") {
			t.Errorf("Expected success message, got: %s", stdoutUninstall.String())
		}
	})

	t.Run("linux", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("Skipping Linux service install test on non-linux platform")
		}

		fakeHome := t.TempDir()

		// Fake credentials to bypass prompt
		appDir := filepath.Join(fakeHome, ".fortinet-autologin")
		os.MkdirAll(appDir, 0700)
		credPath := filepath.Join(appDir, "credentials.json")
		os.WriteFile(credPath, []byte(`{"username":"testuser","password":"testpass"}`), 0600)

		// Test Installation
		cmd := exec.Command(binPath, "-install")
		cmd.Env = append(os.Environ(), "HOME="+fakeHome)

		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stdout

		cmd.Run()

		servicePath := filepath.Join(fakeHome, ".config", "systemd", "user", "fortinet-autologin.service")
		if _, err := os.Stat(servicePath); os.IsNotExist(err) {
			t.Fatalf("systemd service file was not created at %s\nOutput: %s", servicePath, stdout.String())
		}

		// Test Uninstallation
		cmdUninstall := exec.Command(binPath, "-service-uninstall")
		cmdUninstall.Env = append(os.Environ(), "HOME="+fakeHome)

		var stdoutUninstall bytes.Buffer
		cmdUninstall.Stdout = &stdoutUninstall
		cmdUninstall.Stderr = &stdoutUninstall

		cmdUninstall.Run()

		if _, err := os.Stat(servicePath); !os.IsNotExist(err) {
			t.Fatalf("systemd service file was not removed after uninstall\nOutput: %s", stdoutUninstall.String())
		}
	})

	t.Run("windows", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Skipping Windows service test on non-windows platform")
		}

		fakeHome := t.TempDir()

		// Fake credentials to bypass prompt
		appDir := filepath.Join(fakeHome, ".fortinet-autologin")
		os.MkdirAll(appDir, 0700)
		credPath := filepath.Join(appDir, "credentials.json")
		os.WriteFile(credPath, []byte(`{"username":"testuser","password":"testpass"}`), 0600)

		// Ensure task is deleted on exit
		defer func() {
			_ = exec.Command("schtasks", "/end", "/tn", "FortinetAutoLogin").Run()
			_ = exec.Command("schtasks", "/delete", "/tn", "FortinetAutoLogin", "/f").Run()
		}()

		// 1. Test Installation (-service install / -install)
		cmdInstall := exec.Command(binPath, "-service", "install")
		cmdInstall.Env = append(os.Environ(),
			"HOME="+fakeHome,
			"USERPROFILE="+fakeHome,
			"AUTOLOGIN_SKIP_ELEVATION=1",
		)

		var stdoutInstall bytes.Buffer
		cmdInstall.Stdout = &stdoutInstall
		cmdInstall.Stderr = &stdoutInstall

		err := cmdInstall.Run()
		outputInstall := stdoutInstall.String()
		if err != nil {
			t.Fatalf("autologin -service install failed: %v\nOutput: %s", err, outputInstall)
		}

		if !strings.Contains(outputInstall, "Windows Task Scheduler background service installed") {
			t.Errorf("expected success message in output, got: %s", outputInstall)
		}

		// Verify task exists via schtasks /query
		cmdQuery := exec.Command("schtasks", "/query", "/tn", "FortinetAutoLogin")
		if out, err := cmdQuery.CombinedOutput(); err != nil {
			t.Fatalf("schtasks /query failed to find FortinetAutoLogin task: %v\nOutput: %s", err, string(out))
		}

		// 2. Test Uninstallation (-service uninstall)
		cmdUninstall := exec.Command(binPath, "-service", "uninstall")
		cmdUninstall.Env = append(os.Environ(),
			"HOME="+fakeHome,
			"USERPROFILE="+fakeHome,
			"AUTOLOGIN_SKIP_ELEVATION=1",
		)

		var stdoutUninstall bytes.Buffer
		cmdUninstall.Stdout = &stdoutUninstall
		cmdUninstall.Stderr = &stdoutUninstall

		err = cmdUninstall.Run()
		outputUninstall := stdoutUninstall.String()
		if err != nil {
			t.Fatalf("autologin -service uninstall failed: %v\nOutput: %s", err, outputUninstall)
		}

		if !strings.Contains(outputUninstall, "Windows background service uninstalled successfully") {
			t.Errorf("expected uninstall success message, got: %s", outputUninstall)
		}

		// Verify task is deleted via schtasks /query
		cmdQueryAfter := exec.Command("schtasks", "/query", "/tn", "FortinetAutoLogin")
		if err := cmdQueryAfter.Run(); err == nil {
			t.Errorf("expected FortinetAutoLogin task to be deleted, but schtasks /query succeeded")
		}
	})
}
