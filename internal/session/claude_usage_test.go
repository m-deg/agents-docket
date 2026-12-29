package session

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/quota"
	"github.com/stretchr/testify/require"
)

// usageSessions reports the usage of the Claude sessions in two folders that
// are signed in to one account.
type usageSessions struct {
	t       *testing.T
	home    string
	now     time.Time
	records map[string]quota.Snapshot
}

func newUsageSessions(t *testing.T) *usageSessions {
	t.Helper()
	home := withTempAgentDeckHome(t, "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	s := &usageSessions{t: t, home: home, now: time.Now(), records: map[string]quota.Snapshot{}}
	s.signIn("work", "account-a")
	s.signIn("personal", "account-a")
	// Claude draws a new session's status line before its first reply.
	s.records["one"], s.records["two"] = quota.Snapshot{}, quota.Snapshot{}
	return s
}

func (s *usageSessions) slot(name string) ClaudeAccountSlot {
	return ClaudeAccountSlot{Name: name, ConfigDir: filepath.Join(s.home, ".claude-"+name)}
}

func (s *usageSessions) signIn(slot, account string) {
	s.t.Helper()
	autoSignIn(s.t, s.slot(slot).ConfigDir, account)
}

// report draws the status line of a session in the folder of slot "work".
func (s *usageSessions) report(session string, windows ...autoWindow) {
	s.t.Helper()
	s.reportIn("work", session, windows...)
}

func (s *usageSessions) reportIn(slot, session string, windows ...autoWindow) {
	s.t.Helper()
	require.NoError(s.t, s.save(slot, session, windows...))
	s.records[session] = quota.Snapshot{Windows: usageWindows(windows)}
}

func (s *usageSessions) save(slot, session string, windows ...autoWindow) error {
	reading := quota.Snapshot{ID: quota.ProviderClaude, Windows: usageWindows(windows), UpdatedAt: s.now.Unix()}
	report := ClaudeUsageReport{Reading: reading}
	if previous, known := s.records[session]; known {
		report.Previous = &previous
	}
	return SaveClaudeUsage(s.slot(slot), report, s.now)
}

// store returns the cache of a slot or an account.
func (s *usageSessions) store(name string) *quota.Store {
	s.t.Helper()
	store, err := quota.NewStore(name)
	require.NoError(s.t, err)
	return store
}

func (s *usageSessions) requireUsage(slot string, want ...autoWindow) {
	s.t.Helper()
	require.Equal(s.t, usageWindows(want), ClaudeUsage(s.slot(slot)).Windows)
}

func usageWindows(windows []autoWindow) []quota.Window {
	var out []quota.Window
	for _, w := range windows {
		reset := w.resets.Unix()
		out = append(out, quota.Window{Kind: w.kind, Label: string(w.kind), UsedPercentage: w.used, ResetsAt: &reset})
	}
	return out
}

func TestSaveClaudeUsageKeepsTheNewestNumbers(t *testing.T) {
	start := time.Now()
	five := func(used float64, hours int) autoWindow {
		return autoWindow{quota.WindowFiveHour, used, start.Add(time.Duration(hours) * time.Hour)}
	}
	week := func(used float64, hours int) autoWindow {
		return autoWindow{quota.WindowSevenDay, used, start.Add(time.Duration(hours) * time.Hour)}
	}
	tests := []struct {
		name string
		run  func(s *usageSessions)
		want []autoWindow
	}{
		{"an idle session repeats its last number", func(s *usageSessions) {
			s.report("two", five(49, 2))
			s.report("one", five(90, 2))
			s.report("two", five(49, 2))
		}, []autoWindow{five(90, 2)}},
		{"a session in another folder reports less at the same time", func(s *usageSessions) {
			s.reportIn("personal", "two", five(48, 2))
			s.report("one", five(95, 2))
			s.reportIn("personal", "two", five(49, 2))
		}, []autoWindow{five(95, 2)}},
		{"each limit keeps its own newest number", func(s *usageSessions) {
			s.report("one", five(20, 2), week(35, 90))
			s.report("two", week(36, 90))
		}, []autoWindow{five(20, 2), week(36, 90)}},
		{"a limit that has reset is replaced", func(s *usageSessions) {
			s.report("one", five(95, 2), week(34, 90))
			s.report("two", five(94, 2), week(33, 90))
			s.now = start.Add(3 * time.Hour)
			s.report("one", five(2, 7), week(35, 90))
			s.report("two", five(94, 2), week(33, 90))
		}, []autoWindow{five(2, 7), week(35, 90)}},
		{"a report comes after one of its limits has reset", func(s *usageSessions) {
			s.report("one", five(95, 2), week(34, 90))
			s.now = start.Add(3 * time.Hour)
			s.report("one", five(2, 7), week(35, 90))
			s.report("two", five(96, 2), week(36, 90))
		}, []autoWindow{five(2, 7), week(36, 90)}},
		{"a limit starts over before its time", func(s *usageSessions) {
			s.report("one", five(20, 2), week(80, 90))
			s.report("two", five(19, 2), week(79, 90))
			s.report("one", five(21, 2), week(1, 168))
			s.report("two", five(19, 2), week(79, 90))
		}, []autoWindow{five(21, 2), week(1, 168)}},
		{"a limit is reported for the first time", func(s *usageSessions) {
			s.report("one", week(35, 90))
			s.report("two", five(20, 2), week(36, 90))
		}, []autoWindow{five(20, 2), week(36, 90)}},
		{"a session reports its last reply late", func(s *usageSessions) {
			s.report("one", five(90, 2))
			s.report("two", five(29, 2))
		}, []autoWindow{five(90, 2)}},
		{"a session's own number falls because the limit was raised", func(s *usageSessions) {
			s.report("one", week(95, 90))
			s.report("two", week(94, 90))
			s.report("one", week(20, 90))
			s.report("two", week(94, 90))
			s.report("one", week(21, 90))
		}, []autoWindow{week(21, 90)}},
		{"a limit has the same number after its reset", func(s *usageSessions) {
			s.report("one", five(2, 2))
			s.now = start.Add(3 * time.Hour)
			s.report("one", five(2, 7))
		}, []autoWindow{five(2, 7)}},
		{"two limits reset at the same moment", func(s *usageSessions) {
			s.report("one", five(60, 2), week(30, 2))
			s.report("two", five(50, 2), week(20, 2))
			s.report("two", five(51, 2), week(21, 2))
		}, []autoWindow{five(60, 2), week(30, 2)}},
		{"a session's first reply comes after the reset", func(s *usageSessions) {
			s.report("one", five(95, 2))
			s.now = start.Add(3 * time.Hour)
			s.report("two", five(3, 7))
		}, []autoWindow{five(3, 7)}},
		{"a session's first numbers can be from the account before", func(s *usageSessions) {
			s.signIn("work", "account-b")
			s.report("one", five(95, 3))
			s.report("two", five(18, 2))
		}, []autoWindow{five(95, 3)}},
		{"any numbers are better than none", func(s *usageSessions) {
			s.report("unknown", five(40, 2))
		}, []autoWindow{five(40, 2)}},
		{"a session with an unknown past reports more", func(s *usageSessions) {
			s.report("one", five(40, 2))
			s.report("unknown", five(95, 2))
		}, []autoWindow{five(95, 2)}},
		{"a session with an unknown past reports less", func(s *usageSessions) {
			s.report("one", five(95, 2))
			s.report("unknown", five(40, 2))
		}, []autoWindow{five(95, 2)}},
		{"a session with an unknown past can report the account before", func(s *usageSessions) {
			s.signIn("work", "account-b")
			s.report("one", five(18, 3))
			s.report("unknown", five(99, 2))
		}, []autoWindow{five(18, 3)}},
		{"it can do so after the new account's limit has reset", func(s *usageSessions) {
			s.report("one", five(18, 2))
			s.now = start.Add(3 * time.Hour)
			s.report("unknown", five(99, 4))
		}, []autoWindow{five(18, 2)}},
		{"a limit that is over says nothing", func(s *usageSessions) {
			s.report("two", five(99, 2))
			s.now = start.Add(3 * time.Hour)
			s.report("one", five(10, 7))
			s.report("two", five(100, 2))
		}, []autoWindow{five(10, 7)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newUsageSessions(t)
			tt.run(s)
			s.requireUsage("work", tt.want...)
		})
	}
}

func TestClaudeUsageBelongsToTheAccount(t *testing.T) {
	s := newUsageSessions(t)
	week := func(used float64) autoWindow {
		return autoWindow{quota.WindowSevenDay, used, s.now.Add(90 * time.Hour)}
	}
	s.reportIn("personal", "two", week(40))
	s.report("one", week(95))
	s.requireUsage("personal", week(95))

	// Sessions stay open when their folder is signed in to another account.
	s.signIn("work", "account-b")
	s.report("one", week(95))
	require.Zero(t, ClaudeUsage(s.slot("work")))
	s.report("one", week(10))
	s.requireUsage("work", week(10))
	s.requireUsage("personal", week(95))

	s.signIn("work", "account-a")
	s.requireUsage("work", week(95))
}

func TestSaveClaudeUsageCopiesItToTheSlot(t *testing.T) {
	s := newUsageSessions(t)
	start := s.now
	five := func(used float64) autoWindow { return autoWindow{quota.WindowFiveHour, used, start.Add(2 * time.Hour)} }
	s.report("two", five(49))
	s.reportIn("personal", "one", five(90))
	require.Equal(t, usageWindows([]autoWindow{five(49)}), savedClaudeUsage(s.store("work")).Windows)

	// A repeated number still shows that the reading is up to date.
	s.now = start.Add(time.Minute)
	s.report("two", five(49))
	for _, saved := range []quota.Snapshot{savedClaudeUsage(s.store("work")), ClaudeUsage(s.slot("personal"))} {
		require.Equal(t, usageWindows([]autoWindow{five(90)}), saved.Windows)
		require.Equal(t, s.now.Unix(), saved.UpdatedAt)
	}
}

func TestSaveClaudeUsageOfALimitWithoutAReset(t *testing.T) {
	s := newUsageSessions(t)
	week := func(used float64) ClaudeUsageReport {
		window := quota.Window{Kind: quota.WindowSevenDay, UsedPercentage: used}
		reading := quota.Snapshot{ID: quota.ProviderClaude, Windows: []quota.Window{window}}
		return ClaudeUsageReport{Reading: reading, Previous: &quota.Snapshot{}}
	}
	first, repeated := week(40), week(40)
	repeated.Previous = &first.Reading
	for _, report := range []ClaudeUsageReport{first, week(70), repeated, week(50)} {
		require.NoError(t, SaveClaudeUsage(s.slot("work"), report, s.now))
	}
	require.Equal(t, week(70).Reading.Windows, ClaudeUsage(s.slot("work")).Windows)
}

func TestClaudeUsageOfASlotWithoutAnAccountID(t *testing.T) {
	s := newUsageSessions(t)
	five := func(used float64) autoWindow { return autoWindow{quota.WindowFiveHour, used, s.now.Add(2 * time.Hour)} }
	s.signIn("work", "")
	s.report("one", five(90))
	s.report("two", five(49))
	s.requireUsage("work", five(90))
	s.requireUsage("personal")
}

func TestSaveClaudeUsageOfSessionsThatReportAtOnce(t *testing.T) {
	s := newUsageSessions(t)
	five := func(used float64) autoWindow { return autoWindow{quota.WindowFiveHour, used, s.now.Add(2 * time.Hour)} }
	const sessions = 20
	errs := make([]error, sessions)
	var reports sync.WaitGroup
	for i := range sessions {
		reports.Go(func() { errs[i] = s.save([]string{"work", "personal"}[i%2], "unknown", five(float64(i))) })
	}
	reports.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	s.requireUsage("work", five(sessions-1))
}

func TestSaveClaudeUsageGivesUpOnABusyLock(t *testing.T) {
	s := newUsageSessions(t)
	five := func(used float64) autoWindow { return autoWindow{quota.WindowFiveHour, used, s.now.Add(2 * time.Hour)} }
	s.report("one", five(50))
	lock, err := AcquireConfigFileLock(filepath.Join(s.store("account-a").Dir(), "claude.json"))
	require.NoError(t, err)
	defer lock.Release()

	require.ErrorIs(t, s.save("work", "one", five(60)), ErrConfigLockBusy)
	s.requireUsage("work", five(50))
}

// ~/.claude/.claude.json is left over when CLAUDE_CONFIG_DIR named ~/.claude
// once, and still has the account of that time.
func TestClaudeAccountUUIDReadsTheStateFileInUse(t *testing.T) {
	home := withTempAgentDeckHome(t, "")
	inside, beside := filepath.Join(home, ".claude"), home
	autoSignIn(t, inside, "account-inside")
	autoSignIn(t, beside, "account-beside")
	hourAgo := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(inside, ".claude.json"), hourAgo, hourAgo))
	require.Equal(t, "account-beside", claudeAccountUUID(inside))

	dayAgo := hourAgo.Add(-24 * time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(beside, ".claude.json"), dayAgo, dayAgo))
	require.Equal(t, "account-inside", claudeAccountUUID(inside))
}
