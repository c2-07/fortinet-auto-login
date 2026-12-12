package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func printCustomUsage() {
	fmt.Println("Usage: forti [options]")
	fmt.Println("\nAuthentication & Session:")
	fmt.Println("  forti                    Log in to captive portal (default, prompts on first run)")
	fmt.Println("  forti -u <user> -p <pwd> Update saved credentials and authenticate")
	fmt.Println("  forti -ssid \"A,B\"        Restrict auto-login to specific Wi-Fi SSIDs (\"\" to clear)")
	fmt.Println("  forti -clear-creds       Delete saved credentials and active session cache")
	fmt.Println("  forti -logout            Log out of current captive portal session")
	fmt.Println("\nNetwork & Diagnostics:")
	fmt.Println("  forti -status            Inspect network, Fortinet detection & active session")
	fmt.Println("\nBackground Service & Daemon:")
	fmt.Println("  forti -service install   Install event-driven background service (macOS / Linux / Windows)")
	fmt.Println("  forti -service uninstall Remove background service")
	fmt.Println("  forti -service status    Inspect background service state")
	fmt.Println("  forti -daemon [-i 10s]   Run continuous polling daemon in foreground")
	fmt.Println("\nCloudflare WARP Circumvention:")
	fmt.Println("  forti -warp              Intelligently rotate Anycast IPs & ports to connect Cloudflare WARP")
	fmt.Println("  forti -warp-disconnect   Disconnect WARP and restore normal network routing")
	fmt.Println("\nLogs & Maintenance:")
	fmt.Println("  forti -logs [-n 40]      View background service logs (default: last 40 lines)")
	fmt.Println("  forti -logs -f           Live stream / follow logs (like tail -f)")
	fmt.Println("  forti -logs -clear       Clear background log file")
	fmt.Println("\nConfiguration & Campus Settings:")
	fmt.Println("  forti -config            View active configuration and probe endpoints")
	fmt.Println("  forti -config set-host <h> Update campus gateway host (e.g. 192.168.55.253:1003)")
	fmt.Println("  forti -config reset      Reset configuration to factory defaults")
	fmt.Println("  forti -host <host:port>  Temporarily override campus gateway host for this run")
	fmt.Println("  forti -upgrade           Check for and install the latest release from GitHub")
	fmt.Println("  forti -uninstall [-y]    Completely uninstall forti and remove all data")
	fmt.Println("  forti -version           Print version information")
	fmt.Println("")
}

func main() {
	// Custom usage output
	flag.Usage = printCustomUsage

	// Check manual service subcommands before flag.Parse()
	if len(os.Args) > 1 {
		arg1 := strings.ToLower(os.Args[1])
		switch arg1 {
		case "install", "-install", "--install", "service-install", "-service-install", "--service-install":
			installAgent()
			return
		case "service-uninstall", "-service-uninstall", "--service-uninstall":
			uninstallAgent()
			return
		case "service-status", "-service-status", "--service-status":
			serviceStatus()
			return
		case "service", "-service", "--service":
			if len(os.Args) > 2 {
				sub := strings.ToLower(os.Args[2])
				if sub == "install" {
					installAgent()
					return
				}
				if sub == "uninstall" || sub == "remove" {
					uninstallAgent()
					return
				}
				if sub == "status" {
					serviceStatus()
					return
				}
			}
		}
	}

	// Check manual -config subcommand before flag.Parse() to support sub-arguments
	for i, arg := range os.Args[1:] {
		if arg == "-config" || arg == "--config" {
			subCmd := ""
			subVal := ""
			if i+2 < len(os.Args) && !strings.HasPrefix(os.Args[i+2], "-") {
				subCmd = os.Args[i+2]
				if i+3 < len(os.Args) && !strings.HasPrefix(os.Args[i+3], "-") {
					subVal = os.Args[i+3]
				}
			}
			handleConfigCommand(subCmd, subVal)
			return
		}
	}

	// Host override
	flag.StringVar(&runtimeHostOverride, "host", "", "temporary campus gateway host override")
	flag.StringVar(&runtimeHostOverride, "portal", "", "alias for -host")

	// Credentials
	var usernameFlag, passwordFlag, ssidFlag string
	flag.StringVar(&usernameFlag, "username", "", "portal username")
	flag.StringVar(&usernameFlag, "u", "", "shorthand for -username")
	flag.StringVar(&passwordFlag, "password", "", "portal password")
	flag.StringVar(&passwordFlag, "p", "", "shorthand for -password")
	flag.StringVar(&ssidFlag, "ssid", "", "comma-separated Wi-Fi SSID allow-list for background login (\"\" to clear)")

	var clearCredsFlag bool
	flag.BoolVar(&clearCredsFlag, "clear-creds", false, "delete saved credentials and active session cache")
	flag.BoolVar(&clearCredsFlag, "reset-creds", false, "alias for -clear-creds")
	flag.BoolVar(&clearCredsFlag, "delete-creds", false, "alias for -clear-creds")

	// Session & Action flags
	var logoutFlag, keepaliveFlag bool
	flag.BoolVar(&logoutFlag, "logout", false, "log out of the captive portal")
	flag.BoolVar(&logoutFlag, "l", false, "shorthand for -logout")
	flag.BoolVar(&keepaliveFlag, "keepalive", false, "deprecated: runs daemon mode")
	flag.BoolVar(&keepaliveFlag, "k", false, "shorthand for -keepalive")

	// Diagnostics & Status
	var statusFlag, detectFlag bool
	flag.BoolVar(&statusFlag, "status", false, "inspect network, Fortinet gateway detection & active session")
	flag.BoolVar(&detectFlag, "detect", false, "alias for -status")

	// Service & Daemon
	var serviceFlag string
	flag.StringVar(&serviceFlag, "service", "", "manage background service: install | uninstall | status")

	var installFlag, serviceUninstallFlag, fullUninstallFlag, yesFlag bool
	flag.BoolVar(&installFlag, "install", false, "alias for -service install")
	flag.BoolVar(&serviceUninstallFlag, "service-uninstall", false, "remove background service")
	flag.BoolVar(&fullUninstallFlag, "uninstall", false, "completely uninstall forti and remove all data")
	flag.BoolVar(&yesFlag, "yes", false, "skip confirmation prompts (use with -uninstall)")
	flag.BoolVar(&yesFlag, "y", false, "shorthand for -yes")

	var daemonFlag bool
	flag.BoolVar(&daemonFlag, "daemon", false, "run forever, auto re-logging in whenever the session drops")
	flag.BoolVar(&daemonFlag, "d", false, "shorthand for -daemon")

	var intervalFlag time.Duration
	flag.DurationVar(&intervalFlag, "interval", 10*time.Second, "polling interval for -daemon (defaults to config.json)")
	flag.DurationVar(&intervalFlag, "i", 10*time.Second, "shorthand for -interval")

	// Cloudflare WARP Bypass
	var warpFlag, warpDisconnectFlag bool
	flag.BoolVar(&warpFlag, "warp", false, "intelligent Cloudflare WARP Anycast rotation & auto-connection")
	flag.BoolVar(&warpDisconnectFlag, "warp-disconnect", false, "disconnect Cloudflare WARP cleanly")

	// Logs
	var logsFlag, followLogsFlag, clearLogsFlag bool
	flag.BoolVar(&logsFlag, "logs", false, "view background task logs")
	flag.BoolVar(&followLogsFlag, "f", false, "stream/follow background logs live (use with -logs)")
	flag.BoolVar(&followLogsFlag, "follow", false, "shorthand for -f")
	flag.BoolVar(&clearLogsFlag, "clear", false, "clear background logs (use with -logs)")
	flag.BoolVar(&clearLogsFlag, "clean", false, "shorthand for -clear")

	var linesFlag int
	flag.IntVar(&linesFlag, "n", 40, "number of log lines to show with -logs (default 40, 0 for all)")

	// Maintenance
	var upgradeFlag bool
	flag.BoolVar(&upgradeFlag, "upgrade", false, "check for and install latest release from GitHub")

	var versionFlag bool
	flag.BoolVar(&versionFlag, "version", false, "print version information and exit")
	flag.BoolVar(&versionFlag, "v", false, "shorthand for -version")

	// Internal flag (used exclusively by LaunchAgent/systemd)
	var autoFlag bool
	flag.BoolVar(&autoFlag, "auto", false, "internal: run once automatically for background triggers")

	flag.Parse()

	flagsSet := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		flagsSet[f.Name] = true
	})

	// 1. Maintenance & Version
	if versionFlag {
		fmt.Printf("fortinet-auto-login %s, commit %s, built at %s\n", version, commit, date)
		return
	}

	if upgradeFlag {
		if !upgradeCLI() {
			os.Exit(1)
		}
		return
	}

	// 1b. Full Uninstall
	if fullUninstallFlag {
		fullUninstall(yesFlag)
		return
	}

	// 1c. Clear Credentials
	if clearCredsFlag {
		clearCredentials()
		return
	}

	// 1d. Wi-Fi SSID allow-list configuration
	if flagsSet["ssid"] {
		if err := setAllowedSSIDs(ssidFlag); err != nil {
			fmt.Printf("\033[31m[FAIL]\033[0m   Failed to save SSID filter: %v\n", err)
			os.Exit(1)
		}
		allowed := parseSSIDList(ssidFlag)
		if len(allowed) == 0 {
			fmt.Println("\033[32m[OK]\033[0m     Cleared Wi-Fi SSID filter (auto-login enabled on any network).")
		} else {
			fmt.Printf("\033[32m[OK]\033[0m     Allowed Wi-Fi SSIDs updated to: %s\n", strings.Join(allowed, ", "))
		}
		if usernameFlag == "" && passwordFlag == "" && !daemonFlag && !keepaliveFlag && !logoutFlag {
			return
		}
	}

	// 2. Status & Diagnostics
	if statusFlag || detectFlag {
		PrintStatus()
		return
	}

	// 3. Cloudflare WARP Circumvention
	if warpFlag {
		procLock, err := acquireProcessLock("warp")
		if err != nil {
			logf("\033[33m[WARN]\033[0m   Another WARP operation is currently active. Exiting.")
			os.Exit(1)
		}
		defer procLock.Release()
		if !FixAndConnectWarp() {
			procLock.Release()
			os.Exit(1)
		}
		return
	}
	if warpDisconnectFlag {
		if !DisconnectWarp() {
			os.Exit(1)
		}
		return
	}

	// 4. Service Management (consolidated)
	if serviceFlag != "" || installFlag || serviceUninstallFlag {
		action := strings.ToLower(serviceFlag)
		if installFlag || action == "install" {
			installAgent()
			return
		}
		if serviceUninstallFlag || action == "uninstall" || action == "remove" {
			uninstallAgent()
			return
		}
		if action == "status" {
			serviceStatus()
			return
		}
		fmt.Printf("\033[31m[FAIL]\033[0m   Unknown service command: %q. Use 'install', 'uninstall', or 'status'.\n", serviceFlag)
		os.Exit(1)
	}

	// 5. Logs Management
	if logsFlag || followLogsFlag || clearLogsFlag {
		if clearLogsFlag {
			clearLogs()
			return
		}
		viewLogs(followLogsFlag, linesFlag)
		return
	}

	// 6. Internal Background Trigger
	if autoFlag {
		runAutoMode()
		return
	}

	// 7. Credentials initialization for auth actions
	initCredentials(usernameFlag, passwordFlag)

	// 8. Logout
	if logoutFlag {
		procLock, err := acquireProcessLock("auth")
		if err == nil {
			defer procLock.Release()
		}
		if !logout() {
			logf("\033[31m[FAIL]\033[0m   Logout failed")
			procLock.Release()
			os.Exit(1)
		}
		return
	}

	// 9. Daemon / Keepalive (merged)
	if keepaliveFlag {
		logf("\033[33m[NOTE]\033[0m   -keepalive has been consolidated into -daemon (monitoring & transparent re-auth)")
		daemonFlag = true
	}

	if daemonFlag {
		if !flagsSet["interval"] && !flagsSet["i"] {
			intervalFlag = effectiveConfig().daemonInterval()
		}
		procLock, err := acquireProcessLock("daemon")
		if err != nil {
			logf("\033[33m[WARN]\033[0m   Another forti process is already active. Exiting.")
			return
		}
		defer procLock.Release()

		logPath := getLogFilePath()
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err == nil {
			defer f.Close()
			logOut = io.MultiWriter(os.Stdout, &ansiFilterWriter{w: f})
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		daemon(ctx, intervalFlag)
		return
	}

	// 10. Standard Login (Default Action) with Process Lock & WARP coordination
	if !runStandardLogin() {
		os.Exit(1)
	}
}

// standardLoginRetryDelay controls the pause between standard login retries.
// Overrideable in tests.
var standardLoginRetryDelay = 2 * time.Second

func runStandardLogin() bool {
	var procLock *ProcessLock
	var lockErr error
	for waitAttempt := 0; waitAttempt < 10; waitAttempt++ {
		procLock, lockErr = acquireProcessLock("auth")
		if lockErr == nil {
			break
		}
		if waitAttempt == 0 {
			logf("\033[33m[WARN]\033[0m   Another authentication is in progress. Waiting...")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if lockErr != nil {
		logf("\033[31m[FAIL]\033[0m   Could not acquire lock: %v", lockErr)
		return false
	}
	defer procLock.Release()

	client := makeClient()
	logf("\033[34m[NET]\033[0m    Checking internet...")
	state, portalURL := checkInternetState(client)
	if state == authStateLoggedIn {
		logf("\033[32m[OK]\033[0m     Internet connected")
		return true
	}

	warpWasActive := false
	var warpLock *ProcessLock
	if isWarpActive() {
		var wErr error
		warpLock, wErr = acquireProcessLock("warp")
		if wErr != nil {
			logf("\033[33m[WARN]\033[0m   Another WARP operation is currently active. Please wait and retry.")
			return false
		}
		defer warpLock.Release()

		warpWasActive = disconnectWarpForLogin(false)
		if warpWasActive {
			portalURL = ""
			client = makeClient()
		}
	}

	success := false
	for attempt := 1; attempt <= 5; attempt++ {
		if attempt > 1 {
			logf("\033[36m[RETRY]\033[0m  %d/5", attempt)
		}
		if attempt == 1 && portalURL != "" {
			if loginWithPortal(client, portalURL, false, false) {
				success = true
				break
			}
		} else if loginPortal(false, false) {
			success = true
			break
		}
		if attempt < 5 && standardLoginRetryDelay > 0 {
			time.Sleep(standardLoginRetryDelay)
		}
	}
	if !success {
		logf("\033[31m[FAIL]\033[0m   Auth failed")
		return false
	}

	if warpWasActive {
		logf("\033[36m[WARP]\033[0m   Reconnecting Cloudflare WARP via -warp mode...")
		if !reconnectWarpFunc() {
			logf("\033[33m[WARN]\033[0m   Fortinet login succeeded, but WARP reconnection failed. Run 'forti -warp' to retry.")
		}
	}
	return true
}
