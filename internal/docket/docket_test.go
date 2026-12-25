package docket

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeSession struct {
	Session
	State
	profile string
}

// fakeDeck is an Agent Deck whose steps can fail before or after taking effect.
type fakeDeck struct {
	sessions map[string]*fakeSession
	// typing makes a session busy between the tick's look and the archive.
	typing bool
	keys   []string
	// deleted is a profile that no longer exists.
	deleted string
	// fail names a step ("archive"): it returns an error without doing anything.
	fail string
	// late names a step that takes effect and then returns an error, like a timeout.
	late  string
	calls []string
}

func (f *fakeDeck) step(name, id string, apply func(*fakeSession)) error {
	f.calls = append(f.calls, name+" "+id)
	if f.fail == name {
		return errors.New(name + " failed")
	}
	apply(f.sessions[id])
	if f.late == name {
		return errors.New(name + " timed out")
	}
	return nil
}

func (f *fakeDeck) Sessions(profile string) (map[string]Session, error) {
	if f.fail == "sessions" {
		return nil, errors.New("sessions failed")
	}
	if profile == f.deleted {
		return nil, ErrSessionGone
	}
	list := map[string]Session{}
	for id, s := range f.sessions {
		if s.profile != profile {
			continue
		}
		row := s.Session
		row.Archived = s.State.Archived
		list[id] = row
	}
	return list, nil
}

func (f *fakeDeck) ProfileOf(id string) (string, error) {
	if f.fail == "profile" {
		return "", errors.New("profile failed")
	}
	if s := f.sessions[id]; s != nil {
		return s.profile, nil
	}
	return "", nil
}

func (f *fakeDeck) State(profile, id string) (State, error) {
	if f.sessions[id] == nil || f.sessions[id].profile != profile {
		return State{}, ErrSessionGone
	}
	return f.sessions[id].State, nil
}

func (f *fakeDeck) Archive(_, id string) error {
	if f.typing {
		return fmt.Errorf("%w: composer draft", ErrBusy)
	}
	return f.step("archive", id, func(s *fakeSession) { s.State.Archived, s.Stopped = true, true })
}

func (f *fakeDeck) Unarchive(_, id string) error {
	return f.step("unarchive", id, func(s *fakeSession) { s.State.Archived = false })
}

func (f *fakeDeck) Start(_, id string) error {
	return f.step("start", id, func(s *fakeSession) { s.Stopped = false })
}

func (f *fakeDeck) Send(_, id, _, key string) error {
	return f.step("send", id, func(*fakeSession) { f.keys = append(f.keys, key) })
}

type fixture struct {
	t     *testing.T
	store *Store
	deck  *fakeDeck
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	return &fixture{t: t, store: NewStore(t.TempDir()), now: testNow(t), deck: &fakeDeck{
		sessions: map[string]*fakeSession{
			"a": {profile: "default", Session: Session{Title: "Alpha", Group: "p1"}},
			"b": {profile: "default", Session: Session{Title: "Beta", Group: "my-sessions"}},
		},
	}}
}

func (f *fixture) update(fn func(d *Docket)) {
	f.t.Helper()
	if err := f.store.Update(func(d *Docket) error { fn(d); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read() *Docket {
	f.t.Helper()
	d, err := f.store.Read()
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *fixture) postpone(id string, delay time.Duration) {
	f.t.Helper()
	f.update(func(d *Docket) {
		d.Entry(id, "default", f.deck.sessions[id].Title).Postpone(f.now.Add(delay), "", f.deck.sessions[id].State.Archived)
	})
}

// tick runs the timer once, a minute later, and checks its lines.
func (f *fixture) tick(want ...string) {
	f.t.Helper()
	f.now = f.now.Add(time.Minute)
	held := false
	lines, err := Ticker{Store: f.store, Deck: f.deck, Now: f.now, Lock: func(fn func() error) error {
		if held {
			f.t.Error("the lock was taken twice")
		}
		held = true
		defer func() { held = false }()
		return fn()
	}}.All()
	if err != nil {
		f.t.Fatal(err)
	}
	if len(lines)+len(want) > 0 && !reflect.DeepEqual(lines, want) {
		f.t.Fatalf("tick said %q, want %q", lines, want)
	}
}

func TestPostponedSessionIsHiddenAndReturnsRunning(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", 10*time.Minute)
	f.deck.sessions["a"].Busy = "status running"
	f.tick() // Its turn is not over.
	if len(f.deck.calls) != 0 {
		t.Fatalf("a working session was touched: %v", f.deck.calls)
	}
	f.deck.sessions["a"].Busy = ""
	f.tick("Alpha is hidden until it is due")
	f.tick()
	f.now = f.now.Add(10 * time.Minute)
	f.tick("Alpha returned")
	if got := f.deck.sessions["a"].State; got.Archived || got.Stopped {
		t.Fatalf("Alpha returned as %+v, want it open and running", got)
	}
	if want := []string{"archive a", "unarchive a", "start a"}; !reflect.DeepEqual(f.deck.calls, want) {
		t.Fatalf("calls %v, want %v", f.deck.calls, want)
	}
	// It stays on the list until someone opens it.
	f.deck.sessions["a"].Busy = "status starting"
	f.tick()
	if entry := f.read().Sessions["a"]; entry == nil || entry.ReturnedAt == nil || entry.PostponedUntil != nil {
		t.Fatalf("the return was forgotten: %+v", entry)
	}
	f.deck.sessions["a"].SeenAt = f.read().Sessions["a"].ReturnedAt.Truncate(time.Second)
	f.tick()
	if entry := f.read().Sessions["a"]; entry != nil {
		t.Fatalf("an opened session still has an entry: %+v", entry)
	}
}

// A timeout leaves it unknown whether the archive happened. Either way the
// session must return.
func TestPostponedSessionReturnsAfterAnUncertainArchive(t *testing.T) {
	for name, set := range map[string]func(*fakeDeck){
		"archived all the same": func(d *fakeDeck) { d.late = "archive" },
		"not archived":          func(d *fakeDeck) { d.fail = "archive" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.postpone("a", 10*time.Minute)
			set(f.deck)
			f.now = f.now.Add(time.Minute)
			line, err := f.ticker().Session("a")
			if err != nil || !strings.HasPrefix(line, "Alpha could not be hidden") {
				t.Fatalf("got %q, %v", line, err)
			}
			f.deck.fail, f.deck.late = "", ""
			f.tick("Alpha is hidden until it is due")
			f.now = f.now.Add(10 * time.Minute)
			f.tick("Alpha returned")
			if got := f.deck.sessions["a"].State; got.Archived || got.Stopped {
				t.Fatalf("Alpha returned as %+v", got)
			}
		})
	}
}

func (f *fixture) ticker() Ticker {
	return Ticker{Store: f.store, Deck: f.deck, Now: f.now, Lock: func(fn func() error) error { return fn() }}
}

func TestReturnReportsFailuresAndKeepsTheSessionVisible(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", 2*time.Minute)
	f.tick("Alpha is hidden until it is due")
	f.now = f.now.Add(2 * time.Minute)
	f.deck.fail = "unarchive"
	f.tick("Alpha could not return: unarchive failed")
	f.deck.fail = "start"
	f.tick("Alpha returned, but could not be reopened: start failed")
	if f.deck.sessions["a"].State.Archived || f.read().Sessions["a"].ReturnedAt == nil {
		t.Fatal("Alpha is not listed as returned")
	}
	f.tick("Alpha returned, but could not be reopened: start failed")
	f.tick("Alpha returned, but could not be reopened: start failed")
	f.tick() // Not for ever.
}

func TestReturnedSessionIsStartedAgainAfterAFailure(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Minute)
	f.deck.sessions["a"].State = State{Archived: true, Stopped: true}
	f.update(func(d *Docket) { d.Sessions["a"].Hiding = Hidden })
	f.deck.fail = "start"
	f.tick("Alpha returned, but could not be reopened: start failed")
	f.deck.fail = ""
	f.tick("Alpha returned")
	if f.deck.sessions["a"].Stopped {
		t.Fatal("Alpha is not running")
	}
	f.deck.sessions["a"].Stopped = true // Stopped by hand: it stays that way.
	f.tick()
}

func TestSessionThatGotBusySinceTheLookIsNotHidden(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Hour)
	f.deck.typing = true
	f.tick()
	if entry := f.read().Sessions["a"]; entry.Hiding != "" || entry.PostponedUntil == nil {
		t.Fatalf("entry %+v, want it still postponed and not hidden", entry)
	}
	f.deck.typing = false
	f.tick("Alpha is hidden until it is due")
}

func TestPostponingAgainAfterARestoreByHand(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Hour)
	f.tick("Alpha is hidden until it is due")
	f.deck.sessions["a"].State = State{} // restored, and postponed again before a tick saw it
	f.postpone("a", 2*time.Hour)
	f.tick("Alpha is hidden until it is due")
}

func TestDocketFollowsASessionToAnotherProfile(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Hour)
	f.update(func(d *Docket) {
		if _, err := d.AddRepeat("default", "a", "Alpha", "daily 09:00", "report", f.now); err != nil {
			t.Fatal(err)
		}
	})
	f.tick("Alpha is hidden until it is due")
	delete(f.deck.sessions, "b") // Nothing is left in the old profile.
	f.deck.sessions["a"].profile = "work"
	f.deck.fail = "profile"
	f.tick("could not look for Alpha in the other profiles: profile failed")
	f.deck.fail, f.deck.deleted = "", "default"
	f.tick()
	if entry := f.read().Sessions["a"]; entry == nil || entry.Profile != "work" {
		t.Fatalf("entry %+v", entry)
	}
	f.now = f.now.Add(time.Hour)
	f.tick("Alpha returned")

	run := func(want string) {
		t.Helper()
		f.update(func(d *Docket) {
			if got := d.RunRepeat(d.Repeats[0], f.deck, f.now).Result; got != want || d.Repeats[0].Paused {
				t.Fatalf("the repeat said %q (paused %v), want %q", got, d.Repeats[0].Paused, want)
			}
		})
	}
	f.deck.fail = "profile" // An unreadable profile does not mean the session is gone.
	run("failed: profile failed")
	f.deck.fail = ""
	run("queued")
	if repeat := f.read().Repeats[0]; repeat.Profile != "work" {
		t.Fatalf("the repeat stayed with %s", repeat.Profile)
	}

	// Its profile is removed with everything in it.
	f.postpone("a", time.Hour)
	f.update(func(d *Docket) { d.Sessions["a"].Profile = "work" })
	f.deck.sessions, f.deck.deleted = map[string]*fakeSession{}, "work"
	f.update(func(d *Docket) { d.Repeats[0].NextRun = f.now })
	f.tick("repeat 1 for Alpha: paused: the session no longer exists")
	if d := f.read(); len(d.Sessions) != 0 {
		t.Fatalf("entries %v", d.sessionIDs())
	}
}

func TestChangesByHandEndAPostponement(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Hour)
	f.postpone("b", time.Hour)
	f.deck.sessions["b"].Busy = "status running"
	f.tick("Alpha is hidden until it is due")
	f.deck.sessions["a"].State = State{}               // restored in the dashboard
	f.deck.sessions["b"].State = State{Archived: true} // archived in the dashboard
	f.tick("Alpha was restored by hand, so it is no longer postponed", "Beta was archived by hand, so it stays archived")
	f.now = f.now.Add(2 * time.Hour)
	f.tick()
	if d := f.read(); len(d.Sessions) != 0 || !f.deck.sessions["b"].State.Archived {
		t.Fatalf("entries %v, Beta archived %v", d.Sessions, f.deck.sessions["b"].State.Archived)
	}
}

func TestDocketFollowsReplacedRenamedAndRemovedSessions(t *testing.T) {
	f := newFixture(t)
	urgent := 0
	f.update(func(d *Docket) {
		d.Entry("a", "default", "Alpha").Priority = &urgent
		d.Entry("gone", "default", "Gone").Priority = &urgent
		d.Entry("b", "default", "Old name").Priority = &urgent
		if _, err := d.AddRepeat("default", "a", "Alpha", "daily 09:00", "report", f.now); err != nil {
			t.Fatal(err)
		}
	})
	f.deck.sessions["a"].State.Archived, f.deck.sessions["a"].ReplacedBy = true, "a2"
	f.deck.sessions["a2"] = &fakeSession{profile: "default", Session: Session{Title: "Alpha 2", ReplacedBy: "a3"}, State: State{Archived: true}}
	f.deck.sessions["a3"] = &fakeSession{profile: "default", Session: Session{Title: "Alpha 3"}}
	f.tick()
	d := f.read()
	if ids := d.sessionIDs(); !reflect.DeepEqual(ids, []string{"a3", "b"}) {
		t.Fatalf("entries for %v", ids)
	}
	if d.Sessions["a3"].Title != "Alpha 3" || d.Sessions["b"].Title != "Beta" {
		t.Fatalf("titles %q and %q", d.Sessions["a3"].Title, d.Sessions["b"].Title)
	}
	if repeat := d.Repeats[0]; repeat.SessionID != "a3" || repeat.Title != "Alpha 3" {
		t.Fatalf("the repeat stayed with %s (%s)", repeat.SessionID, repeat.Title)
	}
	// A list that is empty or unreadable must not empty the docket.
	sessions := f.deck.sessions
	f.deck.sessions = map[string]*fakeSession{}
	f.tick()
	f.deck.sessions, f.deck.fail = sessions, "sessions"
	f.tick("could not list the sessions of default: sessions failed")
	if len(f.read().Sessions) != 2 {
		t.Fatal("entries were dropped although the sessions could not be listed")
	}
}

func TestTransfer(t *testing.T) {
	f := newFixture(t)
	urgent, low := 0, 3
	until := f.now.Add(time.Hour)
	f.update(func(d *Docket) {
		old := d.Entry("a", "default", "Alpha")
		old.Priority = &urgent
		old.Postpone(until, "after the release", false)
		if !d.Transfer("a", "b", "default", "Beta") {
			t.Fatal("nothing was transferred")
		}
	})
	entry := f.read().Sessions["b"]
	if entry == nil || *entry.Priority != 0 || !entry.PostponedUntil.Equal(until) || entry.Note != "after the release" {
		t.Fatalf("Beta got %+v", entry)
	}
	f.update(func(d *Docket) {
		if d.Transfer("a", "b", "default", "Beta") || d.Transfer("b", "b", "default", "Beta") {
			t.Fatal("an empty transfer reported a change")
		}
		// The replacement's own priority wins, and a hidden session's postponement ends.
		d.Entry("a", "default", "Alpha").Priority = &low
		d.Sessions["b"].Hiding = Hidden
		d.Transfer("b", "a", "default", "Alpha")
	})
	if entry := f.read().Sessions["a"]; *entry.Priority != 3 || entry.PostponedUntil != nil {
		t.Fatalf("Alpha got %+v", entry)
	}
}

func TestRepeat(t *testing.T) {
	f := newFixture(t)
	f.update(func(d *Docket) {
		if _, err := d.AddRepeat("default", "b", "Beta", "Every  5m", "check CI", f.now); err != nil {
			t.Fatal(err)
		}
		if _, err := d.AddRepeat("default", "b", "Beta", "every 5m", " ", f.now); err == nil {
			t.Fatal("an empty prompt was accepted")
		}
	})
	f.tick() // Not due yet.
	f.deck.sessions["b"].Stopped = true
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: queued")
	if want := []string{"start b", "send b"}; !reflect.DeepEqual(f.deck.calls, want) {
		t.Fatalf("calls %v, want %v", f.deck.calls, want)
	}
	f.tick() // The next run is five minutes after this one.

	// Its own prompt still waits, also when a crash kept that out of the history.
	f.update(func(d *Docket) { d.Repeats[0].History = nil })
	f.deck.sessions["b"].Queued = []string{"", f.deck.keys[0]}
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: skipped: the previous prompt is still waiting")
	f.deck.sessions["b"].Queued = []string{"", "agentdocket-11-1"} // Another sender's prompts do not count.
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: queued")

	f.deck.sessions["b"].State.Archived = true
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: skipped: the session is archived")
	f.deck.sessions["b"].State.Archived = false

	// A postponed session gets no prompt, also while it finishes its work.
	f.deck.sessions["b"].Busy = "status running"
	f.postpone("b", time.Hour)
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: skipped: the session is postponed")
	f.update(func(d *Docket) { delete(d.Sessions, "b") })

	// The computer was off: a run that is hours late is left out.
	missed := f.read().Repeats[0].NextRun.Format("Mon Jan 2 15:04")
	f.now = f.now.Add(24 * time.Hour)
	f.tick("repeat 1 for Beta: missed the run of " + missed)
	f.tick()
	f.now = f.now.Add(50 * time.Minute)
	f.tick("repeat 1 for Beta: queued")

	f.deck.fail = "send"
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: failed: send failed")
	f.deck.fail = ""

	delete(f.deck.sessions, "b")
	f.now = f.now.Add(5 * time.Minute)
	f.tick("repeat 1 for Beta: paused: the session no longer exists")
	f.now = f.now.Add(time.Hour)
	f.tick()
	if !f.read().Repeats[0].Paused {
		t.Fatal("the repeat of a removed session still runs")
	}
}

func TestRepeatKeepsLimitedHistory(t *testing.T) {
	repeat := &Repeat{}
	for i := range historyLimit + 5 {
		repeat.record(Run{Result: fmt.Sprint(i)})
	}
	if len(repeat.History) != historyLimit || repeat.LastRun().Result != fmt.Sprint(historyLimit+4) {
		t.Fatalf("%d runs, last %q", len(repeat.History), repeat.LastRun().Result)
	}
}

// The next slot is saved before the send, so a crash cannot repeat a prompt.
func TestRepeatSavesTheNextSlotBeforeSending(t *testing.T) {
	f := newFixture(t)
	f.update(func(d *Docket) {
		if _, err := d.AddRepeat("default", "b", "Beta", "every 5m", "check CI", f.now); err != nil {
			t.Fatal(err)
		}
	})
	due := f.read().Repeats[0].NextRun
	f.now = due
	deck := &crashingDeck{fakeDeck: f.deck, atSend: func() {
		if next := f.read().Repeats[0].NextRun; !next.After(due) {
			t.Errorf("the prompt was sent while the file still said %s", next)
		}
	}}
	ticker := f.ticker()
	ticker.Deck = deck
	if _, err := ticker.All(); err != nil {
		t.Fatal(err)
	}
}

// Every attempt is saved before the start, so an agent whose start ends the
// tick is not started for ever.
func TestReopenSavesTheAttemptBeforeStarting(t *testing.T) {
	f := newFixture(t)
	f.postpone("a", time.Minute)
	f.now = f.now.Add(time.Hour)
	f.deck.sessions["a"].State = State{Stopped: true}
	ticker := f.ticker()
	ticker.Deck = &crashingDeck{fakeDeck: f.deck, atStart: func() {
		if entry := f.read().Sessions["a"]; entry.ReturnedAt == nil || entry.Reopen != reopenTries-1 {
			t.Errorf("the file said %+v when the agent was started", entry)
		}
	}}
	if _, err := ticker.All(); err != nil {
		t.Fatal(err)
	}
}

type crashingDeck struct {
	*fakeDeck
	atSend, atStart func()
}

func (c *crashingDeck) Start(profile, id string) error {
	c.atStart()
	return c.fakeDeck.Start(profile, id)
}

func (c *crashingDeck) Send(profile, id, text, key string) error {
	c.atSend()
	return c.fakeDeck.Send(profile, id, text, key)
}

func TestPriority(t *testing.T) {
	for text, want := range map[string]int{"p0": 0, "P3": 3, " 2 ": 2} {
		if got, err := ParsePriority(text); err != nil || got != want {
			t.Errorf("ParsePriority(%q) = %d, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "p", "p4", "p10", "high", "-1"} {
		if _, err := ParsePriority(text); err == nil {
			t.Errorf("ParsePriority(%q) succeeded", text)
		}
	}
	low := 3
	d := &Docket{Sessions: map[string]*Entry{"set": {Priority: &low}}}
	for _, c := range []struct {
		id, group string
		want      int
	}{{"set", "p0", 3}, {"x", "P0", 0}, {"x", "work/p1", 1}, {"x", "2", unsetPriority}, {"x", "p1-old", unsetPriority}, {"x", "", unsetPriority}} {
		if got := Rank(d.Priority(c.id, c.group)); got != c.want {
			t.Errorf("session %q in %q ranks %d, want %d", c.id, c.group, got, c.want)
		}
	}
}

func TestStoreRefusesNewerAndBrokenFiles(t *testing.T) {
	f := newFixture(t)
	for content, want := range map[string]string{`{"version":2}`: "newer version", `{"version":`: "parsing"} {
		if err := os.WriteFile(f.store.Path(), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		err := f.store.Update(func(*Docket) error { return nil })
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", content, err)
		}
		if data, _ := os.ReadFile(f.store.Path()); string(data) != content {
			t.Errorf("%s was overwritten with %s", content, data)
		}
	}
}
