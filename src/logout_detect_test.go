package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestFastCheckAuthState(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	t.Run("204 returns logged in with single request", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		t.Setenv("FORTINET_CHECK_URL", srv.URL)
		state, portal := fastCheckAuthState(srv.Client())
		if state != authStateLoggedIn || portal != "" {
			t.Fatalf("got (%v, %q), want (authStateLoggedIn, \"\")", state, portal)
		}
		if atomic.LoadInt32(&hits) != 1 {
			t.Errorf("expected exactly 1 probe request, got %d", hits)
		}
	})

	t.Run("captive portal redirect returns logged out with portal URL", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html><body><script>window.location="https://192.168.55.253:1003/fgtauth?abcdef0123456789";</script></body></html>`))
		}))
		defer srv.Close()

		t.Setenv("FORTINET_CHECK_URL", srv.URL)
		state, portal := fastCheckAuthState(srv.Client())
		if state != authStateLoggedOut {
			t.Fatalf("got state %v, want authStateLoggedOut", state)
		}
		want := "https://192.168.55.253:1003/fgtauth?abcdef0123456789"
		if portal != want {
			t.Errorf("portal = %q, want %q", portal, want)
		}
	})
}

func TestDaemonRegularInterval(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	var probeHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probeHits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("FORTINET_CHECK_URL", srv.URL)

	origWatch := localWatchInterval
	origFP := networkFingerprintFunc
	defer func() {
		localWatchInterval = origWatch
		networkFingerprintFunc = origFP
	}()

	localWatchInterval = 15 * time.Millisecond
	networkFingerprintFunc = func() string { return "en0=192.168.1.10/24" }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		// Fixed 40ms interval: without exponential backoff, at least 4 probes should fire in ~220ms.
		daemon(ctx, 40*time.Millisecond)
		close(done)
	}()

	time.Sleep(220 * time.Millisecond)
	cancel()
	<-done

	if got := atomic.LoadInt32(&probeHits); got < 4 {
		t.Errorf("expected regular fixed-interval polling (>=4 probes in 220ms at 40ms interval), got %d", got)
	}
}

func TestDaemon_ReactsImmediatelyToNetworkChange(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	var probeHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probeHits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("FORTINET_CHECK_URL", srv.URL)

	origWatch := localWatchInterval
	origFP := networkFingerprintFunc
	defer func() {
		localWatchInterval = origWatch
		networkFingerprintFunc = origFP
	}()

	localWatchInterval = 20 * time.Millisecond
	var fpVal atomic.Value
	fpVal.Store("en0=192.168.1.10/24")
	networkFingerprintFunc = func() string {
		return fpVal.Load().(string)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		// Long base interval (10s) so only the initial check + network-change trigger should fire
		daemon(ctx, 10*time.Second)
		close(done)
	}()

	// Wait for initial probe
	time.Sleep(60 * time.Millisecond)
	if got := atomic.LoadInt32(&probeHits); got != 1 {
		cancel()
		<-done
		t.Fatalf("expected 1 initial probe, got %d", got)
	}

	// Simulate DHCP / Wi-Fi change -> daemon must probe immediately instead of waiting 10s
	fpVal.Store("en0=192.168.13.228/24")
	time.Sleep(80 * time.Millisecond)
	cancel()
	<-done

	if got := atomic.LoadInt32(&probeHits); got < 2 {
		t.Errorf("expected immediate probe on network change, got only %d total probes", got)
	}
}
