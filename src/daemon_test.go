package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDaemonCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	var tickCount int32
	mockTick := func(wasFortinet *bool) {
		atomic.AddInt32(&tickCount, 1)
	}

	done := make(chan struct{})
	go func() {
		daemonWithTickHandler(ctx, 10*time.Millisecond, mockTick)
		close(done)
	}()

	// Wait for at least 2 ticks
	time.Sleep(35 * time.Millisecond)
	cancel()

	select {
	case <-done:
		// Exited promptly upon context cancellation
		if atomic.LoadInt32(&tickCount) < 1 {
			t.Errorf("expected at least 1 tick, got %d", atomic.LoadInt32(&tickCount))
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("daemon did not terminate promptly upon context cancellation")
	}
}

// setupMockFortinetServer creates an httptest server that simulates a FortiGate
// captive portal lifecycle:
//   - GET /check returns 204 when authenticated, or a window.location redirect to /fgtauth when logged out.
//   - GET /fgtauth returns 200 OK.
//   - POST /fgtauth records events, optionally fails the first N attempts, or authenticates the session.
func setupMockFortinetServer(t *testing.T, failPostCount int, rejectAll bool, events *[]string, mu *sync.Mutex) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var authenticated atomic.Bool
	var postAttempts int32
	var srv *httptest.Server

	record := func(ev string) {
		if events == nil {
			return
		}
		mu.Lock()
		*events = append(*events, ev)
		mu.Unlock()
	}

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/check":
			if authenticated.Load() {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `<html><script>window.location="%s/fgtauth?deadbeef01234567"</script></html>`, srv.URL)
		case "/fgtauth":
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`<html><form method="post"></form></html>`))
				return
			}
			attempt := int(atomic.AddInt32(&postAttempts, 1))
			record("portal_post")
			if rejectAll || attempt <= failPostCount {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`<html>Session failed: temporary error</html>`))
				return
			}
			authenticated.Store(true)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html><b id="countdown">7200</b></html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &authenticated
}

func setupWarpTestHooks(t *testing.T) {
	t.Helper()
	origRunner := cmdRunner
	origLookPath := warpLookPath
	origReconnect := reconnectWarpFunc
	origPoll := warpDisconnectPollInterval
	origTimeout := warpDisconnectTimeout
	origSettle := warpDisconnectSettleDelay
	origRetryDelay := standardLoginRetryDelay
	origUser, origPass := username, password

	warpDisconnectPollInterval = 1 * time.Millisecond
	warpDisconnectTimeout = 50 * time.Millisecond
	warpDisconnectSettleDelay = 0
	standardLoginRetryDelay = 1 * time.Millisecond
	username = "alice"
	password = "secret"

	t.Cleanup(func() {
		cmdRunner = origRunner
		warpLookPath = origLookPath
		reconnectWarpFunc = origReconnect
		warpDisconnectPollInterval = origPoll
		warpDisconnectTimeout = origTimeout
		warpDisconnectSettleDelay = origSettle
		standardLoginRetryDelay = origRetryDelay
		username = origUser
		password = origPass
		InvalidateDetectionCache()
	})
}

func TestDaemonCheckWithWarpStates(t *testing.T) {
	tests := []struct {
		name                string
		warpInstalled       bool
		initialWarpStatus   string
		rejectLogin         bool
		wantDisconnect      bool
		wantReconnect       bool
		wantDisconnectFirst bool
	}{
		{
			name:                "WARP connected disconnects first then reconnects via -warp",
			warpInstalled:       true,
			initialWarpStatus:   "Status update: Connected\nNetwork: healthy",
			wantDisconnect:      true,
			wantReconnect:       true,
			wantDisconnectFirst: true,
		},
		{
			name:                "WARP connecting disconnects first then reconnects via -warp",
			warpInstalled:       true,
			initialWarpStatus:   "Status update: Connecting\nReason: Performing happy eyeballs",
			wantDisconnect:      true,
			wantReconnect:       true,
			wantDisconnectFirst: true,
		},
		{
			name:              "WARP disconnected stays disconnected after login",
			warpInstalled:     true,
			initialWarpStatus: "Status update: Disconnected",
			wantDisconnect:    false,
			wantReconnect:     false,
		},
		{
			name:           "warp-cli missing logs in without WARP calls",
			warpInstalled:  false,
			wantDisconnect: false,
			wantReconnect:  false,
		},
		{
			name:                "WARP connected but login fails keeps WARP disconnected",
			warpInstalled:       true,
			initialWarpStatus:   "Status update: Connected",
			rejectLogin:         true,
			wantDisconnect:      true,
			wantReconnect:       false,
			wantDisconnectFirst: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)
			t.Setenv("USERPROFILE", tmpDir)
			setupWarpTestHooks(t)

			var mu sync.Mutex
			var events []string
			record := func(ev string) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}

			srv, _ := setupMockFortinetServer(t, 0, tt.rejectLogin, &events, &mu)
			t.Setenv("FORTINET_CHECK_URL", srv.URL+"/check")
			t.Setenv("FORTINET_PORTAL_HOST", "127.0.0.1:1")

			if tt.warpInstalled {
				warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
			} else {
				warpLookPath = func(file string) (string, error) { return "", fmt.Errorf("not found") }
			}

			var disconnected atomic.Bool
			var disconnectCalls, reconnectCalls int32
			cmdRunner = func(name string, args ...string) ([]byte, error) {
				cmdStr := name + " " + strings.Join(args, " ")
				switch cmdStr {
				case "warp-cli status":
					if disconnected.Load() {
						return []byte("Status update: Disconnected"), nil
					}
					return []byte(tt.initialWarpStatus), nil
				case "warp-cli disconnect":
					disconnected.Store(true)
					atomic.AddInt32(&disconnectCalls, 1)
					record("warp_disconnect")
					return []byte("Success"), nil
				default:
					return []byte("Success"), nil
				}
			}
			reconnectWarpFunc = func() bool {
				atomic.AddInt32(&reconnectCalls, 1)
				record("warp_reconnect")
				return true
			}

			var wasFortinet bool
			checkDaemonState(srv.Client(), &wasFortinet)

			gotDisc := atomic.LoadInt32(&disconnectCalls) > 0
			gotReconn := atomic.LoadInt32(&reconnectCalls) > 0
			if gotDisc != tt.wantDisconnect {
				t.Errorf("disconnect called = %v, want %v (events=%v)", gotDisc, tt.wantDisconnect, events)
			}
			if gotReconn != tt.wantReconnect {
				t.Errorf("reconnect called = %v, want %v (events=%v)", gotReconn, tt.wantReconnect, events)
			}
			if tt.wantDisconnectFirst {
				discIdx, postIdx, reconnIdx := -1, -1, -1
				for i, ev := range events {
					switch ev {
					case "warp_disconnect":
						if discIdx == -1 {
							discIdx = i
						}
					case "portal_post":
						if postIdx == -1 {
							postIdx = i
						}
					case "warp_reconnect":
						if reconnIdx == -1 {
							reconnIdx = i
						}
					}
				}
				if discIdx == -1 || postIdx == -1 || discIdx >= postIdx {
					t.Errorf("expected warp_disconnect before portal_post, got events=%v", events)
				}
				if tt.wantReconnect && (reconnIdx == -1 || reconnIdx <= postIdx) {
					t.Errorf("expected warp_reconnect after portal_post, got events=%v", events)
				}
			}
		})
	}
}

func TestDaemonSkipsWarpWhenOfflineNotFortinetOrAlreadyConnected(t *testing.T) {
	t.Run("already connected does not disconnect WARP", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		t.Setenv("FORTINET_CHECK_URL", srv.URL)

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnectCalls, reconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == "disconnect" {
				atomic.AddInt32(&disconnectCalls, 1)
			}
			return []byte("Status update: Connected"), nil
		}
		reconnectWarpFunc = func() bool {
			atomic.AddInt32(&reconnectCalls, 1)
			return true
		}

		var wasFortinet bool
		if !checkDaemonState(srv.Client(), &wasFortinet) {
			t.Errorf("expected healthy checkDaemonState to return true")
		}
		if atomic.LoadInt32(&disconnectCalls) != 0 || atomic.LoadInt32(&reconnectCalls) != 0 {
			t.Errorf("expected no WARP changes when internet is already connected")
		}
	})

	t.Run("not on Fortinet network does not disconnect WARP", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		t.Setenv("FORTINET_CHECK_URL", "http://127.0.0.1:1/generate_204")
		t.Setenv("FORTINET_PORTAL_HOST", "127.0.0.1:1")

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnectCalls, reconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == "disconnect" {
				atomic.AddInt32(&disconnectCalls, 1)
			}
			return []byte("Status update: Connected"), nil
		}
		reconnectWarpFunc = func() bool {
			atomic.AddInt32(&reconnectCalls, 1)
			return true
		}

		var wasFortinet bool
		checkDaemonState(makeClient(), &wasFortinet)
		if atomic.LoadInt32(&disconnectCalls) != 0 || atomic.LoadInt32(&reconnectCalls) != 0 {
			t.Errorf("expected no WARP changes when not on a Fortinet network")
		}
	})

	t.Run("yields without disconnecting WARP when manual warp lock is held", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		var mu sync.Mutex
		var events []string
		srv, _ := setupMockFortinetServer(t, 0, false, &events, &mu)
		t.Setenv("FORTINET_CHECK_URL", srv.URL+"/check")

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == "disconnect" {
				atomic.AddInt32(&disconnectCalls, 1)
			}
			return []byte("Status update: Connecting"), nil
		}

		// Hold the warp lock to simulate an active `forti -warp` rotation
		warpLock, err := acquireProcessLock("warp")
		if err != nil {
			t.Fatalf("failed to acquire warp lock: %v", err)
		}
		defer warpLock.Release()

		var wasFortinet bool
		checkDaemonState(srv.Client(), &wasFortinet)
		if atomic.LoadInt32(&disconnectCalls) != 0 {
			t.Errorf("daemon must not disconnect WARP while manual warp lock is held")
		}
	})
}

func TestRunStandardLoginWithWarp(t *testing.T) {
	t.Run("already connected keeps WARP untouched", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		t.Setenv("FORTINET_CHECK_URL", srv.URL)

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnectCalls, reconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == "disconnect" {
				atomic.AddInt32(&disconnectCalls, 1)
			}
			return []byte("Status update: Connected"), nil
		}
		reconnectWarpFunc = func() bool {
			atomic.AddInt32(&reconnectCalls, 1)
			return true
		}

		if !runStandardLogin() {
			t.Fatalf("expected runStandardLogin to return true when already connected")
		}
		if atomic.LoadInt32(&disconnectCalls) != 0 || atomic.LoadInt32(&reconnectCalls) != 0 {
			t.Errorf("expected WARP untouched when already connected")
		}
	})

	t.Run("WARP active disconnects once before retries and reconnects after retry succeeds", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		var mu sync.Mutex
		var events []string
		// Fail attempt 1, succeed on attempt 2 — WARP must still be reconnected!
		srv, _ := setupMockFortinetServer(t, 1, false, &events, &mu)
		t.Setenv("FORTINET_CHECK_URL", srv.URL+"/check")
		t.Setenv("FORTINET_PORTAL_HOST", "127.0.0.1:1")

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnected atomic.Bool
		var disconnectCalls, reconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			cmdStr := name + " " + strings.Join(args, " ")
			switch cmdStr {
			case "warp-cli status":
				if disconnected.Load() {
					return []byte("Status update: Disconnected"), nil
				}
				return []byte("Status update: Connecting\nReason: Connectivity check failed"), nil
			case "warp-cli disconnect":
				disconnected.Store(true)
				atomic.AddInt32(&disconnectCalls, 1)
				mu.Lock()
				events = append(events, "warp_disconnect")
				mu.Unlock()
				return []byte("Success"), nil
			default:
				return []byte("Success"), nil
			}
		}
		reconnectWarpFunc = func() bool {
			atomic.AddInt32(&reconnectCalls, 1)
			mu.Lock()
			events = append(events, "warp_reconnect")
			mu.Unlock()
			return true
		}

		if !runStandardLogin() {
			t.Fatalf("expected runStandardLogin to succeed on retry 2")
		}
		if atomic.LoadInt32(&disconnectCalls) != 1 {
			t.Errorf("expected exactly 1 warp-cli disconnect, got %d", disconnectCalls)
		}
		if atomic.LoadInt32(&reconnectCalls) != 1 {
			t.Errorf("expected reconnectWarpFunc called once after retry succeeded, got %d", reconnectCalls)
		}
		if len(events) < 4 || events[0] != "warp_disconnect" || events[len(events)-1] != "warp_reconnect" {
			t.Errorf("unexpected event order: %v", events)
		}
	})

	t.Run("WARP disconnected stays disconnected after normal login", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("USERPROFILE", tmpDir)
		setupWarpTestHooks(t)

		var mu sync.Mutex
		var events []string
		srv, _ := setupMockFortinetServer(t, 0, false, &events, &mu)
		t.Setenv("FORTINET_CHECK_URL", srv.URL+"/check")
		t.Setenv("FORTINET_PORTAL_HOST", "127.0.0.1:1")

		warpLookPath = func(file string) (string, error) { return "/usr/local/bin/warp-cli", nil }
		var disconnectCalls, reconnectCalls int32
		cmdRunner = func(name string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") == "disconnect" {
				atomic.AddInt32(&disconnectCalls, 1)
			}
			return []byte("Status update: Disconnected"), nil
		}
		reconnectWarpFunc = func() bool {
			atomic.AddInt32(&reconnectCalls, 1)
			return true
		}

		if !runStandardLogin() {
			t.Fatalf("expected runStandardLogin to succeed")
		}
		if atomic.LoadInt32(&disconnectCalls) != 0 {
			t.Errorf("expected no warp-cli disconnect when WARP was already disconnected")
		}
		if atomic.LoadInt32(&reconnectCalls) != 0 {
			t.Errorf("expected no WARP reconnect when WARP was originally disconnected")
		}
	})
}

func TestAuthenticateWithWarpRetry(t *testing.T) {
	origDelay := autoRetryDelay
	autoRetryDelay = 10 * time.Millisecond
	defer func() { autoRetryDelay = origDelay }()

	origHome := os.Getenv("HOME")
	tmpHome := t.TempDir()
	os.Setenv("HOME", tmpHome)
	defer os.Setenv("HOME", origHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, ".fortinet-autologin"), 0700)

	origUser, origPass, origHost := username, password, runtimeHostOverride
	username = "testuser"
	password = "testpass"
	defer func() {
		username = origUser
		password = origPass
		runtimeHostOverride = origHost
	}()

	origLookPath := warpLookPath
	warpLookPath = func(file string) (string, error) { return "", fmt.Errorf("not installed") }
	defer func() { warpLookPath = origLookPath }()

	var portalHits int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fgtauth":
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusOK)
				return
			}
			hit := atomic.AddInt32(&portalHits, 1)
			if hit == 1 {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("temporary failure: failed"))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("keepalive?deadbeef01234567"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	runtimeHostOverride = strings.TrimPrefix(srv.URL, "https://")
	_ = saveConfig(appConfig{
		PortalHost:         runtimeHostOverride,
		CheckURLs:          []string{srv.URL + "/fgtauth"},
		DaemonIntervalSecs: 10,
		RequestTimeoutSecs: 2,
		MaxRetries:         0,
	})

	client := srv.Client()
	// First attempt fails (503 on POST), retry via loginPortal -> probeDirectGateway -> /fgtauth succeeds
	if !authenticateWithWarpRetry(client, srv.URL+"/fgtauth?magic123") {
		t.Fatalf("expected authenticateWithWarpRetry to succeed on retry")
	}
	if got := atomic.LoadInt32(&portalHits); got != 2 {
		t.Errorf("expected 2 portal POST attempts, got %d", got)
	}
}
