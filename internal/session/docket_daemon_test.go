package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/update"
)

func TestDocketUnitsRunOnlyTheDocketTick(t *testing.T) {
	service, err := GenerateSystemdOrdersService()
	if err != nil {
		t.Fatal(err)
	}
	unit, err := docketUnit(service)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unit, `" docket tick`+"\n") || !strings.Contains(unit, "Type=oneshot\nKillMode=process\n") {
		t.Errorf("the service does not run the docket tick, or ends its send workers:\n%s", unit)
	}
	plist, err := GenerateOrdersLaunchdPlist()
	if err != nil {
		t.Fatal(err)
	}
	agent, err := docketUnit(plist)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agent, "<string>docket</string>\n        <string>tick</string>\n    </array>") ||
		!strings.Contains(agent, "<string>"+docketLaunchdLabel+"</string>") {
		t.Errorf("the launchd job does not run the docket tick:\n%s", agent)
	}
	for _, text := range []string{unit, agent} {
		if strings.Contains(text, "orders") {
			t.Errorf("the unit still mentions the standing orders:\n%s", text)
		}
	}
	if _, err := docketUnit("[Service]\nExecStart=other"); err == nil {
		t.Error("an unknown unit was accepted")
	}
}

func TestDocketTimerFollowsTheConfigDirectory(t *testing.T) {
	for goos, name := range map[string]string{"linux": docketUnitBase + ".service", "darwin": docketLaunchdLabel + ".plist"} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		services := InstalledBackgroundServices(update.TimerConfig{GOOS: goos, SystemdUserDir: dir, LaunchAgentsDir: dir})
		if len(services) != 1 || services[0].Path != path {
			t.Errorf("%s: installed services = %v, want the docket tick", goos, services)
		}
	}
}

// A timer that reads another docket would never bring a session back.
func TestDocketTimerRefusesACustomDataDirectory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if path, err := InstallDocketDaemon(); err == nil || !strings.Contains(err.Error(), "XDG_DATA_HOME") {
		t.Fatalf("installed %q, %v", path, err)
	}
}
