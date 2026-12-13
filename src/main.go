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
	fmt.Println("Usage: forti [command] [flags]")
	fmt.Println("\nAuthentication & Session:")
	fmt.Println("  forti                         Log in to captive portal (default, prompts on first run)")
	fmt.Println("  forti login [-u <u> -p <p>]   Update saved credentials and authenticate")
	fmt.Println("  forti clear-creds             Delete saved credentials and active session cache")
	fmt.Println("  forti logout                  Log out of current captive portal session")
	fmt.Println("\nNetwork & Diagnostics:")
	fmt.Println("  forti status                  Inspect network, Fortinet detection & active session")
	fmt.Println("\nBackground Service & Daemon:")
	fmt.Println("  forti service install         Install background service (macOS / Linux / Windows)")
	fmt.Println("  forti service uninstall       Remove background service")
	fmt.Println("  forti service status          Inspect background service state")
	fmt.Println("  forti daemon [-i 10s]         Run continuous polling daemon in foreground")
	fmt.Println("\nCloudflare WARP:")
	fmt.Println("  forti warp                    Rotate Anycast IPs & ports to connect Cloudflare WARP")
	fmt.Println("  forti warp disconnect         Disconnect WARP and restore normal network routing")
	fmt.Println("\nLogs & Maintenance:")
	fmt.Println("  forti logs [-n 40]            View background service logs (default: last 40 lines)")
	fmt.Println("  forti logs -f                 Live stream / follow logs (like tail -f)")
	fmt.Println("  forti logs clear              Clear background log file")
	fmt.Println("  forti config                  View active configuration and probe endpoints")
	fmt.Println("  forti config set-host <h>     Update campus gateway host (e.g. 192.168.55.253:1003)")
	fmt.Println("  forti config reset            Reset configuration to factory defaults")
	fmt.Println("  forti upgrade                 Check for and install the latest release from GitHub")
	fmt.Println("  forti uninstall [-y]          Completely uninstall forti and remove all data")
	fmt.Println("  forti version                 Print version information")
	fmt.Println("  forti help                    Show this help message")
	fmt.Println("\nFlags:")
	fmt.Println("  -u, -username <user>          Portal username (use with -p)")
	fmt.Println("  -p, -password <pwd>           Portal password (use with -u)")
	fmt.Println("  -ssid \"A,B\"                   Restrict auto-login to specific Wi-Fi SSIDs (\"\" to clear)")
	fmt.Println("  -host, -portal <host:port>    Temporarily override campus gateway host for this run")
	fmt.Println("  -i, -interval <dur>           Polling interval for daemon (default: 10s or config.json)")
	fmt.Println("  -n <lines>                    Number of log lines to display with logs (0 for all)")
	fmt.Println("  -f, -follow                   Follow log output live with logs")
	fmt.Println("  -y, -yes                      Skip confirmation prompt with uninstall")
	fmt.Println("  -h, -help                     Show this help message")
	fmt.Println("\nNote: Legacy flag forms for commands (e.g. forti -warp, forti -status) remain supported.")
	fmt.Println("")
}

// valueFlags lists flags that consume the following token as their value when
// not written as -flag=value. Used so flag values (e.g. `-u status`) are never
// mistaken for subcommands.
var valueFlags = map[string]bool{
	"host":     true,
	"portal":   true,
	"username": true,
	"u":        true,
	"password": true,
	"p":        true,
	"ssid":     true,
	"service":  true,
	"interval": true,
	"i":        true,
	"n":        true,
}

// subcommandToFlag maps bare subcommands to their equivalent CLI flag so both
// `forti <cmd>` and legacy `forti -<cmd>` work identically.
var subcommandToFlag = map[string]string{
	"logout":            "-logout",
	"clear-creds":       "-clear-creds",
	"reset-creds":       "-clear-creds",
	"delete-creds":      "-clear-creds",
	"status":            "-status",
	"detect":            "-status",
	"daemon":            "-daemon",
	"keepalive":         "-keepalive",
	"warp":              "-warp",
	"warp-disconnect":   "-warp-disconnect",
	"logs":              "-logs",
	"upgrade":           "-upgrade",
	"uninstall":         "-uninstall",
	"version":           "-version",
	"help":              "-h",
	"auto":              "-auto",
	"install":           "-install",
	"service-install":   "-install",
	"service-uninstall": "-service-uninstall",
}

// extractConfigCommand detects `config`, `-config`, or `--config` (skipping
// values of other flags) and returns its optional subcommand and value.
func extractConfigCommand(args []string) (subCmd, subVal string, found bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "-") {
			name := strings.TrimLeft(arg, "-")
			if strings.ToLower(name) == "config" {
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					subCmd = args[i+1]
					if i+2 < len(args) && !strings.HasPrefix(args[i+2], "-") {
						subVal = args[i+2]
					}
				}
				return subCmd, subVal, true
			}
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
			}
			continue
		}
		if strings.ToLower(arg) == "config" {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				subCmd = args[i+1]
				if i+2 < len(args) && !strings.HasPrefix(args[i+2], "-") {
					subVal = args[i+2]
				}
			}
			return subCmd, subVal, true
		}
	}
	return "", "", false
}

// normalizeArgs translates subcommand invocations (e.g. `forti warp`,
// `forti warp disconnect`, `forti daemon -i 5s`, `forti logs clear`) into
// standard flag arguments so Go's flag package parses trailing flags reliably
// while preserving full backwards compatibility with legacy `-<cmd>` forms.
func normalizeArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") {
			name := strings.ToLower(strings.TrimLeft(arg, "-"))
			switch name {
			case "service-install":
				out = append(out, "-install")
				continue
			case "service-status":
				out = append(out, "-service", "status")
				continue
			case "warp":
				if i+1 < len(args) {
					next := strings.ToLower(args[i+1])
					if next == "disconnect" {
						out = append(out, "-warp-disconnect")
						i++
						continue
					}
					if next == "connect" {
						out = append(out, "-warp")
						i++
						continue
					}
				}
				out = append(out, arg)
				continue
			case "logs":
				out = append(out, arg)
				if i+1 < len(args) {
					switch strings.ToLower(args[i+1]) {
					case "clear", "clean":
						out = append(out, "-clear")
						i++
					case "follow":
						out = append(out, "-f")
						i++
					}
				}
				continue
			}

			out = append(out, arg)
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
			continue
		}

		lower := strings.ToLower(arg)
		switch lower {
		case "login":
			// Default action is login; drop subcommand so trailing flags parse cleanly.
			continue
		case "service":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				out = append(out, "-service", args[i])
			} else {
				out = append(out, "-service", "")
			}
			continue
		case "service-status":
			out = append(out, "-service", "status")
			continue
		case "warp":
			if i+1 < len(args) {
				next := strings.ToLower(args[i+1])
				if next == "disconnect" {
					out = append(out, "-warp-disconnect")
					i++
					continue
				}
				if next == "connect" {
					out = append(out, "-warp")
					i++
					continue
				}
			}
			out = append(out, "-warp")
			continue
		case "logs":
			out = append(out, "-logs")
			if i+1 < len(args) {
				switch strings.ToLower(args[i+1]) {
				case "clear", "clean":
					out = append(out, "-clear")
					i++
				case "follow":
					out = append(out, "-f")
					i++
				}
			}
			continue
		default:
			if mapped, ok := subcommandToFlag[lower]; ok {
				out = append(out, mapped)
			} else {
				out = append(out, arg)
			}
		}
	}
	return out
}

func main() {
	// Custom usage output
	flag.Usage = printCustomUsage

	// Check config / -config subcommand before flag parsing to support sub-arguments
	if subCmd, subVal, ok := extractConfigCommand(os.Args[1:]); ok {
		handleConfigCommand(subCmd, subVal)
		return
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

	_ = flag.CommandLine.Parse(normalizeArgs(os.Args[1:]))

	if flag.NArg() > 0 {
		fmt.Printf("\033[31m[FAIL]\033[0m   Unknown command: %q. Run 'forti help' for usage.\n", flag.Arg(0))
		os.Exit(1)
	}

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
	if flagsSet["service"] || serviceFlag != "" || installFlag || serviceUninstallFlag {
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
		logOut = &ansiFilterWriter{w: os.Stdout}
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
		logf("\033[36m[WARP]\033[0m   Reconnecting Cloudflare WARP via warp mode...")
		if !reconnectWarpFunc() {
			logf("\033[33m[WARN]\033[0m   Fortinet login succeeded, but WARP reconnection failed. Run 'forti warp' to retry.")
		}
	}
	return true
}
