package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/asheshgoplani/agent-deck/internal/platform"
)

// The docket's one-minute timer (`docket tick`) returns postponed sessions and
// sends repeating prompts. It reuses the standing-orders unit files, changing
// only the command and the names, so both follow the same service setup.

const (
	// childenv.InService knows Agent Deck's own services by these prefixes.
	docketUnitBase     = "agent-deck-docket"
	docketLaunchdLabel = "com.agentdeck.docket"
	// DocketSource names the docket's sends in `agent-deck triggers`.
	DocketSource = "agentdocket"
)

func docketUnit(orders string) (string, error) {
	unit := strings.NewReplacer(
		"orders tick --all --source "+OrdersTickSource, "docket tick",
		"<string>orders</string>", "<string>docket</string>",
		"        <string>--all</string>\n        <string>--source</string>\n        <string>"+OrdersTickSource+"</string>\n", "",
		ordersLaunchdLabel, docketLaunchdLabel,
		"Agent Deck standing orders", "Agents Docket",
		// A repeat's prompt is typed by a worker that outlives the tick. By
		// default systemd ends it together with the tick.
		"Type=oneshot\n", "Type=oneshot\nKillMode=process\n",
	).Replace(orders)
	isLaunchd := strings.Contains(unit, "<plist")
	if !strings.Contains(unit, "docket") || strings.Contains(unit, "--all") || (!isLaunchd && !strings.Contains(unit, "KillMode=")) {
		return "", fmt.Errorf("the standing-orders unit changed; update docketUnit")
	}
	return unit, nil
}

func docketLaunchdPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", docketLaunchdLabel+".plist"), nil
}

func docketTimerPath() (string, error) {
	switch platform.Detect() {
	case platform.PlatformMacOS:
		return docketLaunchdPath()
	case platform.PlatformLinux, platform.PlatformWSL2:
		dir, err := SystemdUserDir()
		return filepath.Join(dir, docketUnitBase+".timer"), err
	}
	return "", fmt.Errorf("no timer support on this platform; run 'agentdocket docket tick' every minute from cron")
}

// DocketDaemonInstalled reports whether this host has the docket's timer.
func DocketDaemonInstalled() bool {
	path, err := docketTimerPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// InstallDocketDaemon writes and starts the docket's timer and returns its
// path. Running it again refreshes the unit.
func InstallDocketDaemon() (string, error) {
	path, err := docketTimerPath()
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if data := os.Getenv("XDG_DATA_HOME"); data != "" && filepath.Clean(data) != filepath.Join(home, ".local", "share") {
		// The service would read the docket in the default directory.
		return "", fmt.Errorf("the timer does not support XDG_DATA_HOME; run 'agentdocket docket tick' every minute from cron")
	}
	mac := platform.Detect() == platform.PlatformMacOS
	if !mac && !systemdUserAvailable() {
		return "", fmt.Errorf("systemd user session not available; run 'agentdocket docket tick' every minute from cron")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("creating the timer directory: %w", err)
	}
	if mac {
		orders, err := GenerateOrdersLaunchdPlist()
		if err != nil {
			return "", err
		}
		plist, err := docketUnit(orders)
		if err != nil {
			return "", err
		}
		_ = exec.Command("launchctl", "unload", path).Run()
		if err := os.WriteFile(path, []byte(plist), 0o644); err != nil { //nolint:gosec // G306: launchd reads it
			return "", fmt.Errorf("writing the docket plist: %w", err)
		}
		if err := exec.Command("launchctl", "load", path).Run(); err != nil {
			return "", fmt.Errorf("loading the docket plist: %w", err)
		}
		return path, nil
	}
	orders, err := GenerateSystemdOrdersService()
	if err != nil {
		return "", err
	}
	service, err := docketUnit(orders)
	if err != nil {
		return "", err
	}
	timer := strings.Replace(GenerateSystemdOrdersTimer(), "Agent Deck standing orders tick", "Agents Docket tick", 1)
	for name, unit := range map[string]string{docketServicePath(path): service, path: timer} {
		if err := os.WriteFile(name, []byte(unit), 0o644); err != nil { //nolint:gosec // G306: systemd reads it
			return "", fmt.Errorf("writing the docket timer: %w", err)
		}
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	if err := exec.Command("systemctl", "--user", "enable", "--now", filepath.Base(path)).Run(); err != nil { //nolint:gosec // G204: fixed argv
		return "", fmt.Errorf("enabling the docket timer: %w", err)
	}
	return path, nil
}

func docketServicePath(timer string) string { return strings.TrimSuffix(timer, ".timer") + ".service" }

// UninstallDocketDaemon stops and removes the timer. A missing timer is fine.
func UninstallDocketDaemon() error {
	path, err := docketTimerPath()
	if err != nil {
		return err
	}
	if !DocketDaemonInstalled() {
		return nil
	}
	if platform.Detect() == platform.PlatformMacOS {
		_ = exec.Command("launchctl", "unload", path).Run()
		return os.Remove(path)
	}
	if err := exec.Command("systemctl", "--user", "disable", "--now", filepath.Base(path)).Run(); err != nil { //nolint:gosec // G204: fixed argv
		return fmt.Errorf("stopping the docket timer: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if err := os.Remove(docketServicePath(path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	return nil
}
