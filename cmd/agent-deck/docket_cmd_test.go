package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/docket"
	"github.com/asheshgoplani/agent-deck/internal/needsme"
	"github.com/asheshgoplani/agent-deck/internal/sendqueue"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

// docketFixture runs docket commands against a fake Agent Deck.
type docketFixture struct {
	t       *testing.T
	env     docketEnv
	targets map[string]docketTarget
	states  map[string]docket.State
	waiting needsme.Result
	out     bytes.Buffer
}

func (f *docketFixture) Sessions(string) (map[string]docket.Session, error) {
	list := map[string]docket.Session{}
	for id, target := range f.targets {
		list[id] = docket.Session{Title: target.Title, Group: target.Group, Archived: f.states[id].Archived}
	}
	return list, nil
}

func (f *docketFixture) State(_, id string) (docket.State, error) { return f.states[id], nil }

func (f *docketFixture) Archive(_, id string) error {
	f.states[id] = docket.State{Archived: true, Stopped: true}
	return nil
}

func (f *docketFixture) Unarchive(_, id string) error {
	f.states[id] = docket.State{Stopped: true}
	return nil
}

func (f *docketFixture) Start(_, id string) error {
	f.states[id] = docket.State{}
	return nil
}

func (f *docketFixture) ProfileOf(string) (string, error)          { return "", nil }
func (f *docketFixture) Send(string, string, string, string) error { return nil }

func newDocketFixture(t *testing.T) *docketFixture {
	t.Setenv("AGENTDECK_INSTANCE_ID", "")
	f := &docketFixture{
		t: t,
		targets: map[string]docketTarget{
			"alpha": {ID: "alpha", Title: "Alpha", Group: "p1", Tool: "claude", Resumable: true},
			"beta":  {ID: "beta", Title: "Beta", Group: "my-sessions", Tool: "codex", Resumable: true},
			"logs":  {ID: "logs", Title: "Logs", Tool: "shell"},
		},
		states: map[string]docket.State{},
	}
	now := time.Date(2026, 12, 30, 10, 20, 0, 0, time.Local) // a Wednesday
	f.env = docketEnv{
		store: docket.NewStore(t.TempDir()), deck: f, now: func() time.Time { return now }, out: &f.out, profile: "default",
		resolve: func(ref string) (docketTarget, error) {
			target, ok := f.targets[ref]
			if !ok {
				return docketTarget{}, errors.New("session '" + ref + "' not found")
			}
			return target, nil
		},
		waiting:        func() needsme.Result { return f.waiting },
		timerInstalled: func() bool { return true },
	}
	return f
}

// run executes one command and returns what it printed.
func (f *docketFixture) run(args ...string) string {
	f.t.Helper()
	f.out.Reset()
	if err := runDocket(f.env, args[0], args[1:]); err != nil {
		f.t.Fatalf("%v: %v", args, err)
	}
	return f.out.String()
}

func (f *docketFixture) refuse(want string, args ...string) {
	f.t.Helper()
	if err := runDocket(f.env, args[0], args[1:]); err == nil || !strings.Contains(err.Error(), want) {
		f.t.Errorf("%v: got error %v, want %q", args, err, want)
	}
}

func (f *docketFixture) expect(got, want string) {
	f.t.Helper()
	if got != want {
		f.t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDocketPriorityOverridesTheGroup(t *testing.T) {
	f := newDocketFixture(t)
	f.expect(f.run("priority", "alpha"), "P1 Alpha\n")
	f.expect(f.run("priority", "alpha", "P3"), "Alpha is now P3.\n")
	f.expect(f.run("priority", "alpha"), "P3 Alpha\n")
	f.expect(f.run("priority", "alpha", "off"), "Alpha is now P1.\n")
	f.expect(f.run("priority", "beta", "off"), "Beta has no priority now.\n")
	f.refuse("priority must be p0", "priority", "alpha", "urgent")
	f.refuse("not found", "priority", "missing", "p0")
	f.refuse("Usage: agentdocket ", "priority")
}

func TestDocketNextOrdersByPriorityThenWait(t *testing.T) {
	f := newDocketFixture(t)
	f.expect(f.run("next"), "Nothing needs you now.\n")
	f.waiting = needsme.Result{
		Sessions: []needsme.Session{
			{ID: "beta", Title: "Beta", Group: "my-sessions", Profile: "default", Reason: "asks a question", Since: "2026-12-30T08:00:00Z"},
			{ID: "alpha", Title: "Alpha", Group: "p1", Profile: "default", Reason: "finished", Since: "2026-12-30T09:00:00Z"},
			// The same ID on another computer is another session.
			{ID: "beta", Title: "Mac work", Group: "p0", Host: "codex-mac", Reason: "finished", Since: "2026-12-30T10:00:00Z"},
			{ID: "logs", Title: "Logs", Reason: "finished", Profile: "work"},
		},
		Errors: []needsme.HostError{{Host: "codex-debian", Error: "timeout"}},
	}
	f.expect(f.run("next"), "Could not ask codex-debian (timeout).\n"+
		"P0  Mac work on codex-mac\n    finished\n    agentdocket remote attach codex-mac beta\n3 more. Add --all to list them.\n")
	f.run("priority", "beta", "p0")
	order := func() string {
		var result struct {
			Count    int
			Sessions []nextSession
		}
		if err := json.Unmarshal([]byte(f.run("next", "--all", "--json")), &result); err != nil {
			t.Fatal(err)
		}
		titles := make([]string, len(result.Sessions))
		for i, next := range result.Sessions {
			titles[i] = next.Title
		}
		if result.Count != len(titles) {
			t.Errorf("count %d for %d sessions", result.Count, len(titles))
		}
		return strings.Join(titles, ", ")
	}
	f.expect(order(), "Beta, Mac work, Alpha, Logs")

	// A postponed session is off the list, even while it finishes its turn.
	f.states["beta"] = docket.State{Busy: "status running"}
	f.run("postpone", "beta", "2h")
	f.expect(order(), "Mac work, Alpha, Logs")
	f.states["beta"] = docket.State{}
	f.run("docket", "tick")
	f.states["beta"] = docket.State{} // Restored by hand, before the next tick.
	f.expect(order(), "Beta, Mac work, Alpha, Logs")
	if out := f.run("next", "--all"); !strings.Contains(out, "\n    agentdocket -p work session attach logs\n") ||
		!strings.Contains(out, "\n    agentdocket session attach alpha\n") {
		t.Errorf("the commands to open the sessions are wrong:\n%s", out)
	}
}

func TestDocketPostpone(t *testing.T) {
	f := newDocketFixture(t)
	f.expect(f.run("postpone", "alpha", "fri", "16:00", "--note", "after the release"), "Alpha is hidden until Fri Jan 1 16:00.\n")
	if !f.states["alpha"].Archived {
		t.Fatal("Alpha is still visible")
	}
	f.expect(f.run("postpone", "alpha", "tomorrow"), "Alpha is hidden until Thu Dec 31 09:00.\n")
	f.expect(f.run("docket"), "P1  Alpha  postponed until Thu Dec 31 09:00\n")
	f.expect(f.run("postpone", "alpha", "off"), "Alpha returned\n")
	if got := f.states["alpha"]; got.Archived || got.Stopped {
		t.Fatalf("Alpha returned as %+v", got)
	}
	f.expect(f.run("next"), "P1  Alpha\n    back from being postponed\n    agentdocket session attach alpha\n")
	f.states["alpha"] = docket.State{Archived: true} // by hand, before the next tick
	f.expect(f.run("next"), "Nothing needs you now.\n")
	f.states["alpha"] = docket.State{}

	f.states["beta"] = docket.State{Busy: "background work"}
	f.expect(f.run("postpone", "beta", "14:30"), "Beta returns Wed Dec 30 14:30. It is hidden within a minute after its work ends (background work).\n")
	if f.states["beta"].Archived {
		t.Fatal("a working session was stopped")
	}
	f.refuse("Alpha is not postponed", "postpone", "alpha", "off")
	f.refuse("in the past", "postpone", "alpha", "2026-12-01")
	f.refuse("cannot read the time", "postpone", "alpha", "later")
	f.refuse("this shell session has no saved conversation", "postpone", "logs", "2h")
	f.refuse("Usage: agentdocket ", "postpone", "alpha")
}

// Stopping the caller's own session would end the command with it.
func TestDocketPostponeLeavesTheCallersSessionToTheTimer(t *testing.T) {
	f := newDocketFixture(t)
	t.Setenv("AGENTDECK_INSTANCE_ID", "alpha")
	f.env.timerInstalled = func() bool { return false }
	f.expect(f.run("postpone", "alpha", "3h"),
		"Warning: the docket timer is not installed, so nothing happens by itself. Run agentdocket docket install.\n"+
			"Alpha returns Wed Dec 30 13:20. It is hidden within a minute after its work ends.\n")
	if f.states["alpha"].Archived {
		t.Fatal("the caller's session was stopped")
	}
}

// An archived session can be given a date to come back.
func TestDocketPostponesAnArchivedSession(t *testing.T) {
	f := newDocketFixture(t)
	f.states["alpha"] = docket.State{Archived: true, Stopped: true}
	f.expect(f.run("postpone", "alpha", "1w"), "Alpha is hidden until Wed Jan 6 10:20.\n")
	f.expect(f.run("docket", "tick"), "")
	now := f.env.now().Add(8 * 24 * time.Hour)
	f.env.now = func() time.Time { return now }
	f.expect(f.run("docket", "tick"), "Alpha returned\n")
}

func TestDocketRepeatCommands(t *testing.T) {
	f := newDocketFixture(t)
	f.expect(f.run("repeat"), "No repeats.\n")
	f.expect(f.run("repeat", "beta", "weekdays 09:00", "Check CI"), "Repeat 1 for Beta, next Thu Dec 31 09:00.\n")
	f.expect(f.run("repeat", "skip", "1"), "Skipped one run of repeat 1, next Fri Jan 1 09:00.\n")
	f.expect(f.run("repeat", "skip", "1"), "Skipped one run of repeat 1, next Mon Jan 4 09:00.\n")
	now := f.env.now()
	f.env.now = func() time.Time { return now.Add(7 * 24 * time.Hour) } // The run of Jan 4 is overdue.
	f.expect(f.run("repeat", "skip", "1"), "Skipped one run of repeat 1, next Thu Jan 7 09:00.\n")
	f.env.now = func() time.Time { return now }
	f.expect(f.run("repeat", "pause", "1"), "Paused repeat 1 for Beta.\n")
	f.expect(f.run("repeat", "list"), "1  Beta  weekdays 09:00, paused\n")
	f.expect(f.run("repeat", "resume", "1"), "Resumed repeat 1, next Thu Dec 31 09:00.\n")
	f.expect(f.run("repeat", "run", "1"), "Repeat 1 for Beta: queued\n")
	f.expect(f.run("docket", "transfer", "beta", "alpha"), "Alpha takes over the docket entry of Beta.\n")
	f.expect(f.run("docket"), "\nRepeats:\n1  Alpha  weekdays 09:00, next Thu Dec 31 09:00\n   last Wed Dec 30 10:20: queued\n")
	f.expect(f.run("docket", "transfer", "beta", "alpha"), "The docket has nothing for Beta.\n")
	f.expect(f.run("repeat", "remove", "1"), "Removed repeat 1 for Alpha.\n")
	f.refuse("no repeat has that number", "repeat", "run", "1")
	f.refuse("no repeat has that number", "repeat", "pause", "x")
	f.refuse("cannot read the schedule", "repeat", "beta", "hourly", "Check CI")
	f.refuse("Usage: agentdocket ", "repeat", "beta", "daily")
	f.refuse("unknown docket command", "docket", "frobnicate")
	f.refuse("Usage: agentdocket ", "docket", "transfer", "beta")
}

func TestDocketHelp(t *testing.T) {
	f := newDocketFixture(t)
	f.expect(f.run("docket"), "The docket is empty.\n")
	for command := range docketUsages {
		if out := f.run(command, "alpha", "--help"); !strings.HasPrefix(out, "Usage: agentdocket "+command+" ") {
			t.Errorf("%s --help printed:\n%s", command, out)
		}
	}
	f.refuse("Usage: agentdocket next", "next", "--frobnicate")
}

// The archive decides for itself, whatever the tick saw before.
func TestDocketArchiveChecksRightBeforeItStops(t *testing.T) {
	const profile = "_test-docket-archive"
	wait := docketSendLockWait
	docketSendLockWait = 50 * time.Millisecond
	t.Cleanup(func() { docketSendLockWait = wait })
	storage, err := session.NewStorageWithProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	inst := session.NewInstanceWithTool("recheck", t.TempDir(), "claude")
	inst.ClaudeSessionID = "0b9f3c0e-5d1a-4c57-9a52-3f1f1f0a7c11"
	codex := session.NewInstanceWithTool("recheck codex", t.TempDir(), "codex")
	codex.CodexSessionID = "0199f3c0-5d1a-7c57-9a52-3f1f1f0a7c12"
	if err := saveSessionData(storage, []*session.Instance{inst, codex}, nil); err != nil {
		t.Fatal(err)
	}
	deck := cliDeck{self: "/bin/false"}
	refuses := func(want string) {
		t.Helper()
		if err := deck.Archive(profile, inst.ID); !errors.Is(err, docket.ErrBusy) || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want busy with %q", err, want)
		}
		if state, err := deck.State(profile, inst.ID); err != nil || state.Archived {
			t.Fatalf("state %+v, %v", state, err)
		}
	}

	// The recorded conversation has no transcript: a start would lose it.
	refuses("no saved conversation")
	if err := deck.Start(profile, inst.ID); err == nil || !strings.Contains(err.Error(), "saved conversation was not found") {
		t.Fatalf("start: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	save := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, content, 0o600)
	}
	save(filepath.Join(home, ".claude", "projects", session.ConvertToClaudeDirName(inst.ProjectPath), inst.ClaudeSessionID+".jsonl"),
		`{"type":"user","sessionId":"`+inst.ClaudeSessionID+`","message":{"role":"user","content":"hello"}}`+"\n")

	typing, err := session.AcquireSendLock(inst.ID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	refuses("a prompt is being typed")
	typing.Release()

	queued := &sendqueue.Record{SendID: sendqueue.NewID(time.Now()), State: sendqueue.StateQueued, SessionID: inst.ID, Message: "hello", Key: sendIdempotencyKeyPrefix + "agentdocket-3-1"}
	if err := sendqueue.Save(sendQueueDir(storage), queued); err != nil {
		t.Fatal(err)
	}
	refuses("queued prompt")
	if state, _ := deck.State(profile, inst.ID); !slices.Equal(state.Queued, []string{"agentdocket-3-1"}) {
		t.Fatalf("queued %q", state.Queued)
	}
	if _, err := sendqueue.Update(sendQueueDir(storage), queued.SendID, time.Now(), func(r *sendqueue.Record) { r.State = sendqueue.StateSubmitted }); err != nil {
		t.Fatal(err)
	}

	if err := deck.Archive(profile, inst.ID); err != nil {
		t.Fatal(err)
	}
	if state, err := deck.State(profile, inst.ID); err != nil || !state.Archived {
		t.Fatalf("state %+v, %v", state, err)
	}
	if name, err := deck.ProfileOf(inst.ID); err != nil || name != profile {
		t.Fatalf("profile %q, %v", name, err)
	}
	if _, err := deck.State(profile, "missing"); !errors.Is(err, docket.ErrSessionGone) {
		t.Fatalf("a missing session: %v", err)
	}

	// Codex: a start without the rollout drops the ID and opens a new conversation.
	inst = codex
	refuses("no saved conversation")
	rollout := filepath.Join(home, ".codex", "sessions", "2026", "12", "26", "rollout-2026-12-26T10-00-00-"+codex.CodexSessionID+".jsonl")
	save(rollout, "{}\n")
	t.Cleanup(func() { _ = os.Remove(rollout) })
	codex.Command = "/usr/local/bin/codex" // A start runs this without the conversation's ID.
	if codex.CanReopenConversation() {
		t.Fatal("a custom Codex command counts as resumable")
	}
	codex.Command = "codex"
	accepting, err := session.AcquireCodexAcceptanceLock(codex.CodexSessionID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	refuses("Codex is taking a prompt")
	accepting.Release()
	if err := deck.Archive(profile, codex.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDocketBusyReason(t *testing.T) {
	for _, c := range []struct {
		blockers []string
		want     string
	}{
		{nil, ""},
		{[]string{"client attached", "substate interactive-menu", "dialog open", "no composer", "scheduled wake-up"}, ""},
		{[]string{"substate usage-limit", "no composer"}, ""},
		{[]string{"substate usage-limit"}, ""},
		// Another tmux window is in front, or the tool's screen is not understood.
		{[]string{"substate ", "no composer"}, "no composer"},
		{[]string{"substate hook-lag", "no composer"}, "no composer"},
		{[]string{"substate running", "no composer"}, "substate running"},
		{[]string{"status error", "status stopped"}, ""},
		{[]string{"client attached", "status running"}, "status running"},
		{[]string{"background work"}, "background work"},
		{[]string{"composer draft"}, "composer draft"},
		{[]string{"queued input"}, "queued input"},
		// The pane could not be read, so nothing is known about its work.
		{[]string{"capture failed"}, "capture failed"},
	} {
		if got := busyReason(c.blockers); got != c.want {
			t.Errorf("busyReason(%q) = %q, want %q", c.blockers, got, c.want)
		}
	}
}
