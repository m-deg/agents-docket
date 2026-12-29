package session

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/quota"
)

const (
	autoUUIDDefault = "uuid-default"
	autoUUIDWork    = "uuid-work"
)

type autoWindow struct {
	kind   quota.WindowKind
	used   float64
	resets time.Time
}

// autoFixture is a machine with the plain ~/.claude login plus the slots
// "personal" and "work", each signed in.
func autoFixture(t *testing.T) (home string, cfg *UserConfig) {
	t.Helper()
	home = withTempAgentDeckHome(t, `
[claude]
default_account = "auto"

[profiles.personal.claude]
config_dir = "~/.claude-personal"

[profiles.work.claude]
config_dir = "~/.claude-work"
`)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	autoSignIn(t, home, autoUUIDDefault)
	for dir, uuid := range map[string]string{".claude": "", ".claude-personal": "uuid-personal", ".claude-work": autoUUIDWork} {
		autoWrite(t, filepath.Join(home, dir, ".credentials.json"), `{"signed":"in"}`)
		if uuid != "" {
			autoSignIn(t, filepath.Join(home, dir), uuid)
		}
	}
	cfg, err := LoadUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	return home, cfg
}

// autoSignIn records which account is signed in at dir.
func autoSignIn(t *testing.T, dir, uuid string) {
	t.Helper()
	autoWrite(t, filepath.Join(dir, ".claude.json"), fmt.Sprintf(`{"oauthAccount":{"accountUuid":%q}}`, uuid))
}

func autoWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func autoUsage(t *testing.T, name string, windows ...autoWindow) {
	t.Helper()
	autoUsageAt(t, name, time.Now(), windows...)
}

// autoUsageAt saves a reading where the status line of slot name does: under the
// account signed in there, with a copy under the slot.
func autoUsageAt(t *testing.T, name string, at time.Time, windows ...autoWindow) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".claude-"+name)
	if name == "default" {
		dir = filepath.Join(home, ".claude")
	}
	snap := quota.Snapshot{ID: quota.ProviderClaude, Label: "Claude", UpdatedAt: at.Unix()}
	for _, w := range windows {
		reset := w.resets.Unix()
		snap.Windows = append(snap.Windows, quota.Window{Kind: w.kind, Label: string(w.kind), UsedPercentage: w.used, ResetsAt: &reset})
	}
	for _, owner := range []string{claudeAccountUUID(dir), name} {
		store, err := quota.NewStore(owner)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Save(snap); err != nil {
			t.Fatal(err)
		}
	}
}

func autoOwner(uuid string) string {
	return fmt.Sprintf(`{"type":"session-owner","accountUuid":%q}`, uuid)
}

func autoTurn(at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","model":"claude-opus-5-6","content":[{"type":"text","text":"done"}]}}`, at.UTC().Format(time.RFC3339))
}

func autoRefusal(at time.Time, text string) string {
	return fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"apiErrorStatus":429,"error":"rate_limit","timestamp":%q,"message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":%q}]}}`, at.UTC().Format(time.RFC3339), text)
}

func autoTranscript(t *testing.T, configDir, name string, lines ...string) {
	t.Helper()
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	autoWrite(t, filepath.Join(configDir, "projects", "-code", name+".jsonl"), body)
}

const autoWeekly = "You've hit your weekly limit · resets Dec 29, 9am (America/Los_Angeles)"

func TestAutoAccountPicksMostUsageLeft(t *testing.T) {
	now := time.Now()
	in := func(d time.Duration) time.Time { return now.Add(d) }
	five := func(used float64) autoWindow { return autoWindow{quota.WindowFiveHour, used, in(2 * time.Hour)} }
	week := func(used float64) autoWindow { return autoWindow{quota.WindowSevenDay, used, in(96 * time.Hour)} }

	tests := []struct {
		name  string
		setup func(t *testing.T, home string)
		want  string
	}{
		{"lowest of the fuller window wins", func(t *testing.T, _ string) {
			autoUsage(t, "default", five(10), week(70))
			autoUsage(t, "personal", five(60), week(5))
			autoUsage(t, "work", five(40), week(50))
		}, "work"},
		{"the plain login can win and stays on inherit", func(t *testing.T, _ string) {
			autoUsage(t, "default", five(10), week(20))
			autoUsage(t, "personal", five(60), week(5))
			autoUsage(t, "work", five(40), week(50))
		}, ""},
		{"a full account is skipped", func(t *testing.T, _ string) {
			autoUsage(t, "default", five(90), week(90))
			autoUsage(t, "personal", five(100), week(5))
			autoUsage(t, "work", five(95), week(50))
		}, ""},
		{"a window that has reset counts as empty", func(t *testing.T, _ string) {
			autoUsage(t, "default", week(30))
			autoUsage(t, "personal", autoWindow{quota.WindowFiveHour, 100, in(-time.Minute)}, week(10))
			autoUsage(t, "work", week(20))
		}, "personal"},
		{"a tie follows the slot order", func(t *testing.T, _ string) {
			autoUsage(t, "default", week(30))
			autoUsage(t, "personal", week(20))
			autoUsage(t, "work", week(20))
		}, "personal"},
		{"no reading at all inherits", func(*testing.T, string) {}, ""},
		{"a known account beats one without a reading", func(t *testing.T, _ string) {
			autoUsage(t, "work", week(80))
		}, "work"},
		{"an account without a reading beats full ones", func(t *testing.T, _ string) {
			autoUsage(t, "default", week(100))
			autoUsage(t, "work", week(100))
		}, "personal"},
		{"a signed-out slot is skipped", func(t *testing.T, home string) {
			autoUsage(t, "default", week(50))
			autoUsage(t, "work", week(10))
			for _, f := range []string{".credentials.json", ".claude.json"} {
				if err := os.Remove(filepath.Join(home, ".claude-work", f)); err != nil {
					t.Fatal(err)
				}
			}
		}, ""},
		// Claude removes the account from its settings and leaves the credentials.
		{"a slot is signed out although its credentials file is still there", func(t *testing.T, home string) {
			autoUsage(t, "default", week(50))
			autoUsage(t, "work", week(10))
			autoWrite(t, filepath.Join(home, ".claude-work", ".claude.json"), `{"hasCompletedOnboarding":true}`)
		}, ""},
		{"an API key is a sign-in without an account", func(t *testing.T, home string) {
			autoUsage(t, "default", week(50))
			autoUsage(t, "work", week(10))
			autoWrite(t, filepath.Join(home, ".claude-work", ".claude.json"), `{"primaryApiKey":"fixture"}`)
		}, "work"},
		{"a refused account is skipped although its reading shows room", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-9*time.Hour), autoWeekly))
		}, "work"},
		{"a later answer on the account clears the refusal", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			dir := filepath.Join(home, ".claude")
			autoTranscript(t, dir, "a", autoOwner(autoUUIDDefault), autoRefusal(in(-3*time.Hour), autoWeekly))
			autoTranscript(t, dir, "b", autoOwner(autoUUIDDefault), autoTurn(in(-time.Hour)))
		}, ""},
		{"a refusal from before the last weekly reset is over", func(t *testing.T, home string) {
			autoUsage(t, "default", autoWindow{quota.WindowSevenDay, 1, in(6 * 24 * time.Hour)})
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-30*time.Hour), autoWeekly))
		}, ""},
		{"a refusal ends when its window resets", func(t *testing.T, home string) {
			autoUsage(t, "default", autoWindow{quota.WindowSevenDay, 100, in(-time.Minute)})
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-2*time.Hour), autoWeekly))
		}, ""},
		{"a refusal after a stale reading's reset still counts", func(t *testing.T, home string) {
			autoUsage(t, "default", autoWindow{quota.WindowSevenDay, 40, in(-24 * time.Hour)})
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-2*time.Hour), autoWeekly))
		}, "work"},
		{"a five-hour refusal without a reading ends after five hours", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-6*time.Hour), "You've hit your 5-hour limit · resets 4:10am (America/Los_Angeles)"))
		}, ""},
		// switch-account copies the conversation, refusal included, into the
		// target account, which then writes its own owner row.
		{"a refusal copied from another account is not this one's", func(t *testing.T, home string) {
			autoUsage(t, "default", week(80))
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude-work"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-time.Hour), autoWeekly), autoOwner(autoUUIDWork))
		}, "work"},
		{"folders of one account share its newest reading", func(t *testing.T, home string) {
			autoSignIn(t, filepath.Join(home, ".claude-personal"), autoUUIDWork)
			autoUsage(t, "default", week(30))
			autoUsageAt(t, "work", in(-time.Hour), week(10))
			autoUsage(t, "personal", week(60))
		}, ""},
		{"an idle session in one folder does not hide the account's newest reading", func(t *testing.T, home string) {
			autoSignIn(t, filepath.Join(home, ".claude-personal"), autoUUIDWork)
			autoUsage(t, "default", week(50))
			autoUsage(t, "personal", week(10))
			autoUsageAt(t, "work", in(-time.Minute), week(90))
		}, ""},
		{"the usage of the account before does not count for a new sign-in", func(t *testing.T, home string) {
			autoUsage(t, "default", week(100))
			autoUsage(t, "personal", week(100))
			autoUsage(t, "work", week(100))
			autoSignIn(t, filepath.Join(home, ".claude-work"), "uuid-new")
		}, "work"},
		{"an account refused in one folder is skipped in its other folder", func(t *testing.T, home string) {
			autoSignIn(t, filepath.Join(home, ".claude-personal"), autoUUIDWork)
			autoUsage(t, "default", week(90))
			autoUsage(t, "personal", week(43))
			autoTranscript(t, filepath.Join(home, ".claude-work"), "a", autoOwner(autoUUIDWork), autoRefusal(in(-time.Hour), autoWeekly))
		}, ""},
		{"one model's own cap does not clear a refusal", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-3*time.Hour), autoWeekly),
				autoRefusal(in(-time.Hour), "You've reached your Fable limit. Run /usage-credits to continue"))
		}, "work"},
		{"one model's own cap leaves the account usable", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-time.Hour), "You've reached your Fable limit. Run /usage-credits to continue"))
		}, ""},
		{"another API error says nothing about usage", func(t *testing.T, home string) {
			autoUsage(t, "default", week(43))
			autoUsage(t, "work", week(53))
			serverError := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"apiErrorStatus":500,"error":"server_error","timestamp":%q,"message":{"role":"assistant","model":"<synthetic>","content":[]}}`, in(-time.Minute).UTC().Format(time.RFC3339))
			autoTranscript(t, filepath.Join(home, ".claude"), "a", autoOwner(autoUUIDDefault), autoRefusal(in(-time.Hour), autoWeekly), serverError)
		}, "work"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home, cfg := autoFixture(t)
			tt.setup(t, home)
			if got := DefaultAccountForNewSession(cfg, "projects", nil); got != tt.want {
				t.Fatalf("DefaultAccountForNewSession() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A slot the user really named "auto" keeps meaning that slot, and a
// config_dir scoped to the group still wins.
func TestAutoAccountYieldsToNarrowerChoices(t *testing.T) {
	_, cfg := autoFixture(t)
	autoUsage(t, "work", autoWindow{quota.WindowSevenDay, 5, time.Now().Add(time.Hour)})

	cfg.Groups = map[string]GroupSettings{"pinned": {Claude: GroupClaudeSettings{ConfigDir: "/tmp/claude-pinned"}}}
	if got := DefaultAccountForNewSession(cfg, "pinned", nil); got != "" {
		t.Fatalf("group config_dir lost to auto: %q", got)
	}
	cfg.Profiles["auto"] = ProfileSettings{Claude: ProfileClaudeSettings{ConfigDir: "/tmp/claude-auto"}}
	if got := DefaultAccountForNewSession(cfg, "projects", nil); got != "auto" {
		t.Fatalf("a slot named auto = %q, want auto", got)
	}
}
