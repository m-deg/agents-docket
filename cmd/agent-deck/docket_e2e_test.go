package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/docket"
	"github.com/asheshgoplani/agent-deck/internal/sendqueue"
)

// The docket end to end: the real binary, a real (isolated) tmux server and
// the Claude-like fake that resumes a conversation (restart_resume_e2e_test.go).

func (e *deliveryEnv) docketStore() *docket.Store {
	return docket.NewStore(filepath.Join(e.root, "data", "agent-deck"))
}

// tickAllDue runs the timer's command after making everything due.
func (e *deliveryEnv) tickAllDue() string {
	e.t.Helper()
	if err := e.docketStore().Update(func(d *docket.Docket) error {
		past := time.Now().Add(-time.Second)
		for _, entry := range d.Sessions {
			if entry.PostponedUntil != nil {
				entry.PostponedUntil = &past
			}
		}
		for _, repeat := range d.Repeats {
			repeat.NextRun = past
		}
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	return e.mustRun("docket", "tick")
}

func (e *deliveryEnv) isArchived(f *fakeTarget) bool {
	e.t.Helper()
	var rows []struct {
		ID       string
		Archived bool
	}
	if err := json.Unmarshal([]byte(e.mustRun("list", "--json")), &rows); err != nil {
		e.t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == f.id {
			return row.Archived
		}
	}
	e.t.Fatalf("session %s is gone", f.id)
	return false
}

func (e *deliveryEnv) expectOutput(out, want string) {
	e.t.Helper()
	if !strings.Contains(out, want) {
		e.t.Fatalf("got:\n%s\nwant it to contain %q", out, want)
	}
}

func TestDocketE2E_PostponedConversationReturns(t *testing.T) {
	t.Parallel()
	e := newRestartEnv(t)
	f := e.startFake("alpha", "busy", "")
	writeFile(t, filepath.Join(f.project, ".fake-quick-start"), "", 0o600)
	e.setPhase(f, "busy")
	inOtherSession := []string{"AGENTDECK_INSTANCE_ID=other-1", "CLAUDE_CONFIG_DIR=" + filepath.Join(e.root, "other-account")}
	postpone := func(args ...string) (out, errOut string) {
		out, errOut, _ = e.run("", inOtherSession, append([]string{"postpone", "alpha"}, args...)...)
		return out, errOut
	}

	// Nothing was said yet, so there is no conversation to come back to.
	_, refused := postpone("2h")
	e.expectOutput(refused, "has no saved conversation to continue")

	// The agent is working: the session stays until its turn ends. Commands
	// typed in a session of another Claude account work as well.
	f.reply(t, "on it")
	out, errOut := postpone("2h", "--note", "after the release")
	e.expectOutput(out+errOut, "It is hidden within a minute after its work ends (status running).")
	e.expectOutput("|"+e.mustRun("docket", "tick")+"|", "||")
	if e.isArchived(f) {
		t.Fatal("a working session was hidden")
	}
	f.reply(t, "the work is done")
	e.setPhase(f, "idle")
	writeFile(t, filepath.Join(f.project, ".fake-phase"), "idle", 0o600)
	e.expectOutput(e.mustRun("docket", "tick"), "alpha is hidden until it is due")
	if !e.isArchived(f) || e.paneText(f) != "" {
		t.Fatal("the session is still open")
	}
	e.expectOutput(e.mustRun("next"), "Nothing needs you now.")

	// It returns with its conversation, and without anyone starting it.
	out, errOut = postpone("off")
	e.expectOutput(out+errOut, "alpha returned\n")
	if e.isArchived(f) {
		t.Fatal("the session did not return")
	}
	var shown struct {
		TmuxSession string `json:"tmux_session"`
		ClaudeSID   string `json:"claude_session_id"`
	}
	if err := json.Unmarshal([]byte(e.mustRun("session", "show", f.id, "--json")), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.ClaudeSID != f.claudeSID {
		t.Fatalf("it returned with conversation %s, want %s", shown.ClaudeSID, f.claudeSID)
	}
	f.tmux = shown.TmuxSession
	e.waitPane(f, "the returned session at its prompt", func(p string) bool { return strings.Contains(p, "❯") })
	launched := exec.Command("tmux", "display-message", "-p", "-t", f.tmux, "#{pane_start_command}")
	launched.Env = e.env
	command, err := launched.Output()
	if err != nil || !strings.Contains(string(command), "--resume "+f.claudeSID) || strings.Contains(string(command), "other-account") {
		t.Fatalf("it did not resume its conversation: %v\n%s", err, command)
	}
	e.expectOutput(e.mustRun("next", "--all"), "alpha")
	if entry := e.docketEntry(f); entry == nil || entry.ReturnedAt == nil || entry.Note != "after the release" {
		t.Fatalf("the return is not on the docket: %+v", entry)
	}
	// The dashboard's own control client is not a visit.
	control := exec.Command("tmux", "-C", "attach", "-t", f.tmux)
	control.Env = e.env
	controlIn, err := control.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := control.Start(); err != nil {
		t.Fatal(err)
	}
	e.waitClients(f, 1)
	e.mustRun("docket", "tick")
	if e.docketEntry(f) == nil {
		t.Fatal("the return was forgotten before anyone opened the session")
	}
	_ = controlIn.Close()
	_ = control.Wait()
	e.waitClients(f, 0)

	// A look with the command that next prints takes it off the docket, even
	// when it was too short for a tick to see the terminal.
	attach := exec.Command("python3", "-I", "-c", "import pty,sys; pty.spawn(sys.argv[1:])",
		e.bin, "-p", deliveryE2EProfile, "session", "attach", f.id)
	attach.Env = append(append([]string{}, e.env...), "TERM=xterm-256color")
	stdin, err := attach.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := attach.Start(); err != nil {
		t.Fatal(err)
	}
	e.waitClients(f, 1)
	_ = stdin.Close()
	_ = attach.Process.Kill()
	_ = attach.Wait()
	e.mustRun("docket", "tick")
	if entry := e.docketEntry(f); entry != nil {
		t.Fatalf("the opened session is still on the docket: %+v", entry)
	}
}

// Nothing the owner or another session typed may be lost by hiding a session.
func TestDocketE2E_PostponedSessionKeepsItsInput(t *testing.T) {
	t.Parallel()
	e := newRestartEnv(t)
	f := e.startFake("gamma", "idle", "")
	writeFile(t, filepath.Join(f.project, ".fake-quick-start"), "", 0o600)
	f.reply(t, "ready")
	e.mustRun("repeat", "gamma", "daily 09:00", "check CI")
	stays := func(why string) {
		t.Helper()
		e.expectOutput("|"+e.mustRun("docket", "tick")+"|", "||")
		if e.isArchived(f) {
			t.Fatalf("the session was hidden with %s", why)
		}
	}
	tmux := func(args ...string) {
		t.Helper()
		cmd := exec.Command("tmux", args...)
		cmd.Env = e.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
	}

	// A draft, also when another window of the session covers it.
	tmux("send-keys", "-t", f.tmux, "-l", "half a thought")
	e.waitPane(f, "the draft", func(p string) bool { return strings.Contains(p, "half a thought") })
	e.expectOutput(e.mustRun("postpone", "gamma", "2h"), "It is hidden within a minute after its work ends (composer draft).")
	stays("a draft")
	tmux("new-window", "-t", f.tmux, "printf '❯ '; sleep 600") // a shell whose prompt looks like Claude's
	stays("a draft in the window behind")
	// Also when a usage limit explains why no prompt is to be seen.
	limited := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"apiErrorStatus":429,"error":"rate_limit","timestamp":%q,`+
		`"sessionId":%q,"message":{"role":"assistant","content":[{"type":"text","text":"You've hit your session limit"}]}}`+"\n",
		time.Now().UTC().Format(time.RFC3339Nano), f.claudeSID)
	appendFileCLI(t, f.transcript, limited)
	stays("a draft in the window behind and a usage limit")
	// The window in front can stay after its command ended.
	tmux("set-option", "-w", "-t", f.tmux, "remain-on-exit", "on")
	tmux("respawn-pane", "-k", "-t", f.tmux, "true")
	issue2530WaitFor(t, 15*time.Second, "the end of the command in front", func() bool {
		dead := exec.Command("tmux", "display-message", "-p", "-t", f.tmux, "#{pane_dead}")
		dead.Env = e.env
		out, err := dead.Output()
		return err == nil && strings.TrimSpace(string(out)) == "1"
	})
	stays("a draft behind a window whose command ended")
	tmux("kill-window", "-t", f.tmux)
	stays("a draft and a usage limit")
	tmux("send-keys", "-t", f.tmux, "C-c")
	e.waitPane(f, "the empty prompt", func(p string) bool { return !strings.Contains(p, "half a thought") })

	// A prompt that waits in the queue. The repeat adds none to a postponed session.
	dir := filepath.Join(e.root, "data", "agent-deck", "profiles", deliveryE2EProfile, "sendqueue")
	queued := &sendqueue.Record{SendID: sendqueue.NewID(time.Now()), State: sendqueue.StateQueued, SessionID: f.id, Message: "from another session"}
	if err := sendqueue.Save(dir, queued); err != nil {
		t.Fatal(err)
	}
	stays("a queued prompt")
	if err := e.docketStore().Update(func(d *docket.Docket) error {
		d.Repeats[0].NextRun = time.Now().Add(-time.Second)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.expectOutput(e.mustRun("docket", "tick"), "repeat 1 for gamma: skipped: the session is postponed")
	if _, err := sendqueue.Update(dir, queued.SendID, time.Now(), func(r *sendqueue.Record) { r.State = sendqueue.StateCancelled }); err != nil {
		t.Fatal(err)
	}
	e.expectOutput(e.mustRun("docket", "tick"), "gamma is hidden until it is due")

	// Without its transcript a start would open an empty conversation.
	if err := os.Rename(f.transcript, f.transcript+".away"); err != nil {
		t.Fatal(err)
	}
	e.expectOutput(e.tickAllDue(), "gamma returned, but could not be reopened: its saved conversation was not found")
	if err := os.Rename(f.transcript+".away", f.transcript); err != nil {
		t.Fatal(err)
	}
	e.expectOutput(e.mustRun("docket", "tick"), "gamma returned")
}

// The timer names no profile. A profile that was removed since must not end its
// run, which would keep everything else waiting.
func TestDocketE2E_TimerRunsPastARemovedProfile(t *testing.T) {
	t.Parallel()
	e := newDeliveryEnv(t)
	if err := e.docketStore().Update(func(d *docket.Docket) error {
		for i, title := range []string{"first", "second"} {
			d.Repeats = append(d.Repeats, &docket.Repeat{
				ID: i + 1, Profile: "removed", SessionID: title, Title: title, Schedule: "daily 09:00", Prompt: "check CI", NextRun: time.Now(),
			})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tick := exec.Command(e.bin, "docket", "tick")
	tick.Env = e.env
	out, err := tick.CombinedOutput()
	if err != nil {
		t.Fatalf("docket tick: %v\n%s", err, out)
	}
	for _, want := range []string{"repeat 1 for first: paused", "repeat 2 for second: paused"} {
		e.expectOutput(string(out), want)
	}
}

func (e *deliveryEnv) waitClients(f *fakeTarget, want int) {
	e.t.Helper()
	issue2530WaitFor(e.t, 15*time.Second, "the clients of the session", func() bool {
		clients := exec.Command("tmux", "list-clients", "-t", f.tmux)
		clients.Env = e.env
		out, err := clients.Output()
		return err == nil && strings.Count(string(out), "\n") == want
	})
}

func (e *deliveryEnv) docketEntry(f *fakeTarget) *docket.Entry {
	e.t.Helper()
	d, err := e.docketStore().Read()
	if err != nil {
		e.t.Fatal(err)
	}
	return d.Sessions[f.id]
}

func TestDocketE2E_RepeatTypesItsPromptOnce(t *testing.T) {
	t.Parallel()
	e := newRestartEnv(t)
	f := e.startFake("beta", "idle", "")
	writeFile(t, filepath.Join(f.project, ".fake-quick-start"), "", 0o600)
	f.reply(t, "ready")
	token := deliveryToken("REPEAT")
	e.expectOutput(e.mustRun("repeat", "beta", "daily 09:00", token+" check CI\nand report"), "Repeat 1 for beta, next ")
	e.expectOutput(e.tickAllDue(), "repeat 1 for beta: queued")
	issue2530WaitFor(t, 20*time.Second, "the prompt in the conversation", func() bool { return f.received(t, token) == 1 })
	e.expectOutput("|"+e.mustRun("docket", "tick")+"|", "||")

	// While the agent works its prompt waits, and the next run adds no second one.
	e.setPhase(f, "busy")
	e.expectOutput(e.tickAllDue(), "repeat 1 for beta: queued")
	e.expectOutput(e.tickAllDue(), "repeat 1 for beta: skipped: the previous prompt is still waiting")
	e.setPhase(f, "idle")
	issue2530WaitFor(t, 40*time.Second, "the waiting prompt", func() bool { return f.received(t, token) == 2 })

	// A stopped session is reopened first, in the same conversation.
	e.mustRun("session", "stop", f.id)
	e.expectOutput(e.tickAllDue(), "repeat 1 for beta: queued")
	issue2530WaitFor(t, 30*time.Second, "the third prompt in the same conversation", func() bool { return f.received(t, token) == 3 })
	e.expectOutput(e.mustRun("docket", "list"), "beta  daily 09:00, next ")
	e.mustRun("repeat", "remove", "1")
	if got := f.received(t, token); got != 3 {
		t.Fatalf("the prompt arrived %d times, want 3", got)
	}
}
