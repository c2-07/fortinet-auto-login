package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func getCurrentSSID() (string, error) {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("cmd", "/c", "netsh wlan show interfaces | findstr SSID").Output()
		lines := strings.Split(string(out), "\n")
		for _, line := range lines {
			if strings.Contains(line, "SSID") && !strings.Contains(line, "BSSID") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					return strings.TrimSpace(parts[1]), nil
				}
			}
		}
		return "", fmt.Errorf("disconnected or not found")
	} else if runtime.GOOS == "darwin" {
		out, err := exec.Command("networksetup", "-listallhardwareports").Output()
		if err != nil {
			return "", err
		}
		lines := strings.Split(string(out), "\n")
		var iface string
		for i, line := range lines {
			if strings.Contains(line, "Wi-Fi") && i+1 < len(lines) {
				parts := strings.Fields(lines[i+1])
				if len(parts) >= 2 && parts[0] == "Device:" {
					iface = parts[1]
					break
				}
			}
		}
		if iface == "" {
			return "", fmt.Errorf("no wifi interface found")
		}
		out, err = exec.Command("networksetup", "-getairportnetwork", iface).Output()
		if err != nil {
			return "", err
		}
		outStr := string(out)
		if strings.Contains(outStr, "Current Wi-Fi Network: ") {
			parts := strings.SplitN(outStr, ": ", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1]), nil
			}
		}
		if strings.Contains(outStr, "not associated") {
			statusOut, _ := exec.Command("ifconfig", iface).Output()
			if strings.Contains(string(statusOut), "status: active") {
				return "", fmt.Errorf("Location Privacy")
			}
			return "", fmt.Errorf("disconnected")
		}
		return "", fmt.Errorf("unknown macOS error")
	} else {
		out, err := exec.Command("iwgetid", "-r").Output()
		if err != nil {
			return "", err
		}
		ssid := strings.TrimSpace(string(out))
		if ssid == "" {
			return "", fmt.Errorf("disconnected")
		}
		return ssid, nil
	}
}

func notifyCredentialsNeeded() bool {
	notifiedFile := credentialsFilePath() + ".notified"
	if _, err := os.Stat(notifiedFile); err == nil {
		return false
	}

	if runtime.GOOS == "darwin" {
		script := `display notification "Invalid or missing credentials. Please run forti in your terminal to update them." with title "Fortinet Auto Login"`
		exec.Command("osascript", "-e", script).Run()
		os.WriteFile(notifiedFile, []byte("1"), 0644)
		return true
	} else if runtime.GOOS == "linux" {
		exec.Command("notify-send", "Fortinet Auto Login", "Invalid or missing credentials. Please run forti in your terminal to update them.", "-u", "critical").Run()
		os.WriteFile(notifiedFile, []byte("1"), 0644)
		return true
	} else if runtime.GOOS == "windows" {
		script := `$wshell = New-Object -ComObject Wscript.Shell; $wshell.Popup("Invalid or missing credentials. Please run forti in your terminal to update them.", 0, "Fortinet Auto Login", 0x30)`
		exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script).Run()
		os.WriteFile(notifiedFile, []byte("1"), 0644)
		return true
	}
	return false
}

func installAgent() {
	_, ok := loadCredentials()
	if !ok {
		promptCredentials()
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Failed to locate executable:", err)
		return
	}

	if runtime.GOOS == "darwin" {
		installDarwin(exe)
	} else if runtime.GOOS == "linux" {
		installLinux(exe)
	} else if runtime.GOOS == "windows" {
		installWindows(exe)
	} else {
		fmt.Println("\033[31m[FAIL]\033[0m   Auto-install is only supported on macOS, Linux, and Windows")
	}
}

func uninstallAgent() {
	if runtime.GOOS == "darwin" {
		uninstallDarwin()
	} else if runtime.GOOS == "linux" {
		uninstallLinux()
	} else if runtime.GOOS == "windows" {
		uninstallWindows()
	} else {
		fmt.Println("\033[31m[FAIL]\033[0m   Auto-uninstall is only supported on macOS, Linux, and Windows")
	}
}

func serviceStatus() {
	if runtime.GOOS == "darwin" {
		serviceStatusDarwin()
	} else if runtime.GOOS == "linux" {
		serviceStatusLinux()
	} else if runtime.GOOS == "windows" {
		serviceStatusWindows()
	} else {
		fmt.Println("\033[31m[FAIL]\033[0m   Service status is not supported on this OS")
	}
}

// buildWindowsTaskXML returns a Task Scheduler 1.2 XML definition that avoids
// schtasks's restrictive defaults (battery stop/disallow and 72-hour kill limit),
// hides the background window, and restarts on failure.
// Note: Windows schtasks /create /xml expects UTF-16 encoding in the XML prolog
// matching a UTF-16LE (with BOM) file; declaring UTF-8 causes schtasks to fail
// with "(1,40)::ERROR: unable to switch the encoding".
func buildWindowsTaskXML(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Fortinet Captive Portal Auto-Login Daemon</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>-daemon</Arguments>
    </Exec>
  </Actions>
</Task>
`, xmlEscape(exe))
}

// encodeUTF16LEWithBOM encodes a UTF-8 string as UTF-16LE with a leading BOM
// (0xFF, 0xFE), which is the native encoding expected by Windows schtasks /xml.
func encodeUTF16LEWithBOM(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	buf := make([]byte, 2+len(u16)*2)
	buf[0] = 0xFF
	buf[1] = 0xFE
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[2+i*2:], v)
	}
	return buf
}

func installWindows(exe string) {
	// schtasks needs admin
	if ensureAdmin("install") {
		return
	}

	taskName := "FortinetAutoLogin"

	tmpFile, err := os.CreateTemp("", "forti-task-*.xml")
	if err != nil {
		fmt.Printf("\033[31m[FAIL]\033[0m   Failed to create temporary task XML: %v\n", err)
		return
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := tmpFile.Write(encodeUTF16LEWithBOM(buildWindowsTaskXML(exe))); err != nil {
		_ = tmpFile.Close()
		fmt.Printf("\033[31m[FAIL]\033[0m   Failed to write task XML: %v\n", err)
		return
	}
	_ = tmpFile.Close()

	cmd := exec.Command("schtasks",
		"/create",
		"/tn", taskName,
		"/xml", tmpPath,
		"/f",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Printf("\033[31m[FAIL]\033[0m   Failed to create scheduled task via schtasks: %v (%s)\n", err, strings.TrimSpace(string(out)))
		return
	}

	_ = exec.Command("schtasks", "/run", "/tn", taskName).Run()

	logPath := getLogFilePath()
	fmt.Println("\033[32m[OK]\033[0m     Windows Task Scheduler background service installed and started!")
	fmt.Println("\033[36m[INFO]\033[0m   Runs automatically at logon (battery-safe, no 72h limit, auto-restart on failure)")
	fmt.Printf("\033[36m[INFO]\033[0m   Logs: %s\n", logPath)
}

func uninstallWindows() {
	// schtasks needs admin
	if ensureAdmin("uninstall") {
		return
	}

	taskName := "FortinetAutoLogin"

	_ = exec.Command("schtasks", "/end", "/tn", taskName).Run()
	cmd := exec.Command("schtasks", "/delete", "/tn", taskName, "/f")
	if err := cmd.Run(); err != nil {
		fmt.Println("\033[33m[WARN]\033[0m   Task not found or could not be removed via schtasks")
		return
	}

	fmt.Println("\033[32m[OK]\033[0m     Windows background service uninstalled successfully")
}

func serviceStatusWindows() {
	taskName := "FortinetAutoLogin"
	out, err := exec.Command("schtasks", "/query", "/tn", taskName, "/fo", "csv", "/nh").Output()
	if err != nil {
		fmt.Println("\033[33m[INFO]\033[0m   Background service: Not installed")
		fmt.Println("\033[36m[TIP]\033[0m    Run: forti service install")
		return
	}

	parts := strings.Split(strings.TrimSpace(string(out)), ",")
	status := "Installed"
	if len(parts) >= 3 {
		status = strings.Trim(parts[2], "\" \r\n")
	}

	fmt.Printf("\033[32m[OK]\033[0m     Background service: Installed (State: %s)\n", status)
	fmt.Println("\033[36m[INFO]\033[0m   Task: FortinetAutoLogin (Trigger: onlogon)")
}

func serviceStatusDarwin() {
	plistPath := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "com.fortinet.autologin.plist")
	if _, err := os.Stat(plistPath); os.IsNotExist(err) {
		fmt.Println("\033[33m[INFO]\033[0m   Background service: Not installed")
		fmt.Println("\033[36m[TIP]\033[0m    Run: forti service install")
		return
	}

	out, _ := exec.Command("launchctl", "list").Output()
	if strings.Contains(string(out), "com.fortinet.autologin") {
		fmt.Println("\033[32m[OK]\033[0m     Background service: Installed and loaded (launchd)")
	} else {
		fmt.Println("\033[33m[WARN]\033[0m   Background service: Installed but not loaded in launchctl")
	}
}

func serviceStatusLinux() {
	home, _ := os.UserHomeDir()
	servicePath := filepath.Join(home, ".config", "systemd", "user", "fortinet-autologin.service")
	if _, err := os.Stat(servicePath); os.IsNotExist(err) {
		fmt.Println("\033[33m[INFO]\033[0m   Background service: Not installed")
		fmt.Println("\033[36m[TIP]\033[0m    Run: forti service install")
		return
	}

	out, _ := exec.Command("systemctl", "--user", "is-active", "fortinet-autologin.service").Output()
	state := strings.TrimSpace(string(out))
	if state == "active" {
		fmt.Println("\033[32m[OK]\033[0m     Background service: Installed and active (systemd)")
	} else {
		fmt.Printf("\033[33m[WARN]\033[0m   Background service: Installed (State: %s)\n", state)
	}
}

func installDarwin(exe string) {
	plistPath := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "com.fortinet.autologin.plist")
	plistContent := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.fortinet.autologin</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>-auto</string>
    </array>
    <key>StartInterval</key>
    <integer>120</integer>
    <key>WatchPaths</key>
    <array>
        <string>/Library/Preferences/SystemConfiguration/com.apple.airport.preferences.plist</string>
        <string>/Library/Preferences/SystemConfiguration/NetworkInterfaces.plist</string>
        <string>/Library/Preferences/SystemConfiguration/preferences.plist</string>
        <string>/var/run/resolv.conf</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
    </dict>
    <key>StandardOutPath</key>
    <string>/tmp/autologin.log</string>
    <key>StandardErrorPath</key>
    <string>/tmp/autologin.err.log</string>
</dict>
</plist>`, xmlEscape(exe))

	err := os.WriteFile(plistPath, []byte(plistContent), 0644)
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   LaunchAgent write error:", err)
		return
	}

	exec.Command("launchctl", "unload", plistPath).Run()
	err = exec.Command("launchctl", "load", plistPath).Run()
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   LaunchAgent load error:", err)
		return
	}

	fmt.Println("\033[32m[OK]\033[0m     Installed successfully")
	fmt.Println("\033[36m[INFO]\033[0m   Hybrid service active (instant Wi-Fi/network triggers + 2m fallback watchdog)")
	fmt.Println("\033[36m[INFO]\033[0m   Logs: /tmp/autologin.log")
}

func uninstallDarwin() {
	plistPath := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "com.fortinet.autologin.plist")

	if _, err := os.Stat(plistPath); os.IsNotExist(err) {
		fmt.Println("\033[33m[WARN]\033[0m   Agent is not installed")
		return
	}

	exec.Command("launchctl", "unload", plistPath).Run()
	err := os.Remove(plistPath)
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Failed to remove LaunchAgent:", err)
		return
	}

	fmt.Println("\033[32m[OK]\033[0m     Uninstalled successfully")
}

func installLinux(exe string) {
	home, _ := os.UserHomeDir()
	systemdDir := filepath.Join(home, ".config", "systemd", "user")
	err := os.MkdirAll(systemdDir, 0755)
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Failed to create systemd user directory:", err)
		return
	}

	servicePath := filepath.Join(systemdDir, "fortinet-autologin.service")
	serviceContent := fmt.Sprintf(`[Unit]
Description=Fortinet Auto Login Daemon
After=network-online.target

[Service]
Environment="PATH=/usr/local/bin:/usr/bin:/bin"
ExecStart=%s -daemon
Restart=always
RestartSec=5
StandardOutput=append:/tmp/autologin.log
StandardError=append:/tmp/autologin.err.log

[Install]
WantedBy=default.target
`, exe)

	err = os.WriteFile(servicePath, []byte(serviceContent), 0644)
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Systemd service write error:", err)
		return
	}

	exec.Command("systemctl", "--user", "daemon-reload").Run()
	err = exec.Command("systemctl", "--user", "enable", "--now", "fortinet-autologin.service").Run()
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Systemd service enable error:", err)
		return
	}

	fmt.Println("\033[32m[OK]\033[0m     Installed successfully")
	fmt.Println("\033[36m[INFO]\033[0m   Background service active (systemd)")
	fmt.Println("\033[36m[INFO]\033[0m   Logs: /tmp/autologin.log")
}

func uninstallLinux() {
	home, _ := os.UserHomeDir()
	servicePath := filepath.Join(home, ".config", "systemd", "user", "fortinet-autologin.service")

	if _, err := os.Stat(servicePath); os.IsNotExist(err) {
		fmt.Println("\033[33m[WARN]\033[0m   Service is not installed")
		return
	}

	exec.Command("systemctl", "--user", "disable", "--now", "fortinet-autologin.service").Run()
	err := os.Remove(servicePath)
	if err != nil {
		fmt.Println("\033[31m[FAIL]\033[0m   Failed to remove systemd service:", err)
		return
	}
	exec.Command("systemctl", "--user", "daemon-reload").Run()

	fmt.Println("\033[32m[OK]\033[0m     Uninstalled successfully")
}

func clearLogs() {
	logPath := getLogFilePath()
	err := os.WriteFile(logPath, []byte(""), 0644)
	if err != nil {
		fmt.Printf("\033[31m[FAIL]\033[0m   Failed to clear logs: %v\n", err)
		return
	}
	fmt.Printf("\033[32m[OK]\033[0m     Logs cleared (%s)\n", logPath)
}

func viewLogs(follow bool, linesCount int) {
	logPath := getLogFilePath()

	if !follow {
		content, err := os.ReadFile(logPath)
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Printf("\033[33m[INFO]\033[0m   No logs found yet. The background task might not have started or hasn't printed anything.\n")
			} else {
				fmt.Printf("\033[31m[FAIL]\033[0m   Could not read logs: %v\n", err)
			}
			return
		}
		if len(content) == 0 {
			fmt.Printf("\033[33m[INFO]\033[0m   Log file is empty (%s).\n", logPath)
			return
		}

		lines := strings.Split(strings.TrimRight(string(content), "\r\n"), "\n")
		start := 0
		if linesCount > 0 && len(lines) > linesCount {
			start = len(lines) - linesCount
			fmt.Printf("\033[36m[LOGS]\033[0m   Showing last %d lines of %s:\n", linesCount, logPath)
		} else {
			fmt.Printf("\033[36m[LOGS]\033[0m   Showing all %d lines of %s:\n", len(lines), logPath)
		}
		for _, l := range lines[start:] {
			fmt.Println(l)
		}
		return
	}

	// Follow / streaming mode (tail -f)
	fmt.Printf("\033[36m[LOGS]\033[0m   Streaming %s (Press Ctrl+C to exit)...\n", logPath)

	file, err := os.Open(logPath)
	if err != nil {
		fmt.Printf("\033[31m[FAIL]\033[0m   Could not open log file: %v\n", err)
		return
	}
	defer file.Close()

	// Print last 20 lines first
	content, _ := os.ReadFile(logPath)
	if len(content) > 0 {
		lines := strings.Split(strings.TrimRight(string(content), "\r\n"), "\n")
		start := 0
		if len(lines) > 20 {
			start = len(lines) - 20
		}
		for _, l := range lines[start:] {
			fmt.Println(l)
		}
	}

	// Seek to end of file
	_, _ = file.Seek(0, io.SeekEnd)
	reader := bufio.NewReader(file)

	for {
		line, err := reader.ReadString('\n')
		if err == nil {
			fmt.Print(line)
			continue
		}
		if err == io.EOF {
			time.Sleep(250 * time.Millisecond)
			continue
		}
		break
	}
}

// stripInstallerPathBlock removes only the exact block written by install.sh
// (the installer comment and the export PATH line immediately following it),
// leaving all other user lines untouched.
func stripInstallerPathBlock(content string) (string, bool) {
	const (
		installerComment = "# Added by fortinet-auto-login installer"
		installerExport  = `export PATH="$HOME/.local/bin:$PATH"`
	)

	hadTrailingNewline := strings.HasSuffix(content, "\n")
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	filtered := make([]string, 0, len(lines))
	changed := false

	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == installerComment {
			changed = true
			// Drop the export line added right after the comment, if present.
			if i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == installerExport {
				i++
			}
			// Drop a single blank separator line install.sh wrote before the comment.
			if len(filtered) > 0 && strings.TrimSpace(filtered[len(filtered)-1]) == "" {
				filtered = filtered[:len(filtered)-1]
			}
			continue
		}
		filtered = append(filtered, lines[i])
	}

	if !changed {
		return content, false
	}
	out := strings.Join(filtered, "\n")
	if hadTrailingNewline && out != "" {
		out += "\n"
	}
	return out, true
}

func cleanShellPathUnix() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	rcFiles := []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".profile"),
	}
	for _, rc := range rcFiles {
		contentBytes, err := os.ReadFile(rc)
		if err != nil {
			continue
		}
		if newContent, changed := stripInstallerPathBlock(string(contentBytes)); changed {
			_ = os.WriteFile(rc, []byte(newContent), 0o644)
		}
	}
}

func cleanShellPathWindows() {
	script := `
		$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
		if ($userPath) {
			$filtered = ($userPath -split ';' | Where-Object { $_ -and $_ -notlike '*fortinet-auto-login*' -and $_ -notlike '*.fortinet-autologin*' }) -join ';'
			[Environment]::SetEnvironmentVariable("Path", $filtered, "User")
		}
	`
	_ = exec.Command("powershell", "-NoProfile", "-Command", script).Run()
}

func confirmUninstall(in io.Reader) bool {
	fmt.Println("\033[33m[WARN]\033[0m   This will remove:")
	fmt.Println("           - Background service (launchd / systemd / Task Scheduler)")
	fmt.Println("           - Saved credentials, config, and session cache (~/.fortinet-autologin)")
	fmt.Println("           - Background log files and installer PATH block")
	fmt.Println("           - The forti executable itself")
	fmt.Print("Proceed with complete uninstall? [y/N]: ")

	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func fullUninstall(skipConfirm bool) {
	if !skipConfirm && !confirmUninstall(os.Stdin) {
		fmt.Println("\033[36m[INFO]\033[0m   Uninstall cancelled.")
		return
	}

	fmt.Println("\033[33m[UNINSTALL]\033[0m Completely uninstalling forti...")

	// 1. Remove background service
	uninstallAgent()

	// 2. Disconnect WARP and restore any settings modified by -warp
	if _, err := exec.LookPath("warp-cli"); err == nil {
		_, _ = cmdRunner("warp-cli", "disconnect")
		resetWarpSettings()
	}

	// 3. Remove data directory
	appDir := getAppDir()
	if err := os.RemoveAll(appDir); err != nil {
		fmt.Printf("\033[33m[WARN]\033[0m   Could not remove data dir: %v\n", err)
	} else {
		fmt.Printf("\033[32m[OK]\033[0m     Removed configuration and credentials (%s)\n", appDir)
	}

	// 4. Remove log files
	logPath := getLogFilePath()
	_ = os.Remove(logPath)
	_ = os.Remove(logPath + ".old")
	_ = os.Remove("/tmp/autologin.err.log")
	fmt.Println("\033[32m[OK]\033[0m     Removed daemon log files")

	// 5. Clean shell PATH modifications
	if runtime.GOOS != "windows" {
		cleanShellPathUnix()
	} else {
		cleanShellPathWindows()
	}
	fmt.Println("\033[32m[OK]\033[0m     Cleaned shell PATH configuration")

	// 6. Remove executable itself
	if exe, err := os.Executable(); err == nil {
		fmt.Printf("\033[32m[OK]\033[0m     Removing executable binary at %s\n", exe)
		if runtime.GOOS == "windows" {
			old := exe + ".old"
			_ = os.Remove(old)
			_ = os.Rename(exe, old)
		} else {
			_ = os.Remove(exe)
		}
	}

	fmt.Println("\033[32m[OK]\033[0m     forti has been completely uninstalled from this system.")
}
