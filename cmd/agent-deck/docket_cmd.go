package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/childenv"
	"github.com/asheshgoplani/agent-deck/internal/docket"
	"github.com/asheshgoplani/agent-deck/internal/needsme"
	"github.com/asheshgoplani/agent-deck/internal/sendqueue"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

// docketUsages is each command's help (docs/docket.md).
var docketUsages = map[string]string{
	"next": `Usage: agentdocket next [--all] [--json]

Show the session to look at now, on this computer or a remote: the most urgent
first, then the one that waits longest.

Options:
  --all   List every session that waits for you, in that order
  --json  Output as JSON`,

	"priority": `Usage: agentdocket priority <session> [p0|p1|p2|p3|off]

Show, set or clear a session's priority. P0 is the most urgent. A session in a
group named p0 to p3 has that priority until you set another. Sessions without a
priority rank with P2.
` + docketSessionHelp,

	"postpone": `Usage: agentdocket postpone <session> <when> [--note text]
       agentdocket postpone <session> off

Stop and hide a session until then. It returns with its conversation reopened.
A session that is working is hidden when its work ends. "off" brings it back now.
This works for Claude and Codex sessions.
` + docketSessionHelp + `
<when>     45m, 3h, 2d, 1w, 14:30, tomorrow, "fri 16:00" or "2027-01-05 08:30".
           A day without a time means 09:00.`,

	"repeat": `Usage: agentdocket repeat <session> "<schedule>" "<prompt>"
       agentdocket repeat [list]
       agentdocket repeat pause|resume|skip|run|remove <number>

Send a prompt to a session on a schedule. It is typed when the agent is idle, and
a stopped session is reopened first. "skip" leaves out the next run and "run"
sends the prompt now.
` + docketSessionHelp + `
<schedule> "every 30m", "daily 09:00", "weekdays 09:00", "weekends 10:00" or
           "mon,thu 14:30". The shortest interval is 5 minutes.`,

	"docket": `Usage: agentdocket docket [list] [--json]
       agentdocket docket tick
       agentdocket docket transfer <session> <session that replaces it>
       agentdocket docket install|uninstall

List priorities, postponed sessions and repeats. "tick" applies what is due, which
the timer does every minute. "transfer" hands a session's entry to the session
that replaces it. "install" and "uninstall" manage this computer's timer.

See also: agentdocket next, priority, postpone and repeat, each with --help.`,
}

const docketSessionHelp = `
<session>  An ID, a title, or . for the session you are in.`

const (
	docketLockWait = 60 * time.Second
	// docketCallWait bounds one Agent Deck command. Reopening an agent on a
	// busy computer is the slowest.
	docketCallWait = 2 * time.Minute
)

// docketSendLockWait is short, because the next tick tries again.
var docketSendLockWait = 5 * time.Second

// docketEnv is what the docket commands need from the outside world.
type docketEnv struct {
	store   *docket.Store
	deck    docket.Deck
	now     func() time.Time
	out     io.Writer
	resolve func(ref string) (docketTarget, error)
	waiting func() needsme.Result
	profile string
	timer   func(install bool) (string, error)
	// timerInstalled reports whether something runs the tick every minute.
	timerInstalled func() bool
}

// docketTarget is a session named on the command line.
type docketTarget struct {
	ID, Title, Group, Tool string
	// Resumable: a stopped session continues its saved conversation.
	Resumable bool
}

func handleDocket(profile, command string, args []string) {
	dir, err := session.GetAgentDeckDir()
	if err != nil {
		docketFail(err)
	}
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	profile = session.GetEffectiveProfile(profile)
	if os.Getenv("AGENTDECK_INSTANCE_ID") != "" {
		// The caller runs inside a session. Its account must not decide where
		// another session's conversation is looked up.
		_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
		_ = os.Unsetenv("CODEX_HOME")
	}
	env := docketEnv{
		store: docket.NewStore(dir), deck: cliDeck{self: self}, now: time.Now, out: os.Stdout, profile: profile,
		resolve: func(ref string) (docketTarget, error) { return resolveDocketTarget(profile, ref) },
		waiting: func() needsme.Result {
			return needsme.Collect(context.Background(), needsme.Options{Sources: needsme.DefaultSources(self, profile)})
		},
		timer: func(install bool) (string, error) {
			if install {
				return session.InstallDocketDaemon()
			}
			return "", session.UninstallDocketDaemon()
		},
		timerInstalled: session.DocketDaemonInstalled,
	}
	if err := runDocket(env, command, args); err != nil {
		docketFail(err)
	}
}

func resolveDocketTarget(profile, ref string) (docketTarget, error) {
	if ref == "." {
		if ref = os.Getenv("AGENTDECK_INSTANCE_ID"); ref == "" {
			return docketTarget{}, errors.New(". means the session you are in, and this terminal is not one")
		}
	}
	instances, release, err := openSessionInstances(profile)
	defer release()
	if err != nil {
		return docketTarget{}, err
	}
	inst, message, _ := ResolveSession(ref, instances)
	if inst == nil {
		return docketTarget{}, errors.New(message)
	}
	return docketTarget{
		ID: inst.ID, Title: inst.Title, Group: inst.GroupPath, Tool: inst.Tool,
		Resumable: inst.CanReopenConversation(),
	}, nil
}

func docketFail(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	exitCLI(1)
}

func runDocket(env docketEnv, command string, args []string) error {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Fprintln(env.out, docketUsages[command])
		return nil
	}
	switch command {
	case "next":
		return docketNext(env, args)
	case "priority":
		return docketPriority(env, args)
	case "postpone":
		return docketPostpone(env, args)
	case "repeat":
		return docketRepeat(env, args)
	}
	verb := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "list":
		return docketList(env, args)
	case "tick":
		lines, err := env.ticker().All()
		for _, line := range lines {
			fmt.Fprintln(env.out, line)
		}
		return err
	case "transfer":
		return docketTransfer(env, args)
	case "install", "uninstall":
		path, err := env.timer(verb == "install")
		if err != nil {
			return err
		}
		if verb == "install" {
			fmt.Fprintf(env.out, "Docket timer installed (every minute): %s\n", path)
		} else {
			fmt.Fprintln(env.out, "Docket timer removed.")
		}
		return nil
	}
	return fmt.Errorf("unknown docket command %q\n\n%s", verb, docketUsages["docket"])
}

// locked runs fn while no other docket command or tick can change the file.
func (env docketEnv) locked(fn func() error) error {
	lock, err := session.AcquireConfigFileLockTimeout(env.store.Path(), docketLockWait)
	if err != nil {
		return fmt.Errorf("another docket command is still running: %w", err)
	}
	defer lock.Release()
	return fn()
}

func (env docketEnv) update(fn func(d *docket.Docket) error) error {
	return env.locked(func() error { return env.store.Update(fn) })
}

func (env docketEnv) ticker() docket.Ticker {
	return docket.Ticker{Store: env.store, Deck: env.deck, Now: env.now(), Lock: env.locked}
}

func (env docketEnv) warnWithoutTimer() {
	if !env.timerInstalled() {
		fmt.Fprintln(env.out, "Warning: the docket timer is not installed, so nothing happens by itself. Run agentdocket docket install.")
	}
}

func parseDocketFlags(fs *flag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(normalizeArgs(fs, args)); err != nil {
		return fmt.Errorf("%w\n\n%s", err, docketUsages[fs.Name()])
	}
	return nil
}

func docketUsageError(command string) error { return errors.New(docketUsages[command]) }

type nextSession struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Host     string `json:"host"`
	Profile  string `json:"profile"`
	Priority *int   `json:"priority"`
	Reason   string `json:"reason"`
	Since    string `json:"since"`
}

// openCommand is what to type to open the session, in a shell that uses profile.
func (s nextSession) openCommand(profile string) string {
	if s.Host != "" {
		return "agentdocket remote attach " + s.Host + " " + s.ID
	}
	if s.Profile != profile {
		return "agentdocket -p " + s.Profile + " session attach " + s.ID
	}
	return "agentdocket session attach " + s.ID
}

// docketSessions looks up the docket's sessions in Agent Deck's list. A
// profile that cannot be read counts as having every session, without groups.
func docketSessions(deck docket.Deck, d *docket.Docket) map[string]docket.Session {
	lists := map[string]map[string]docket.Session{}
	found := map[string]docket.Session{}
	for id, entry := range d.Sessions {
		list, asked := lists[entry.Profile]
		if !asked {
			list, _ = deck.Sessions(entry.Profile)
			lists[entry.Profile] = list
		}
		if session, exists := list[id]; exists {
			found[id] = session
		} else if len(list) == 0 {
			found[id] = docket.Session{Title: entry.Title}
		}
	}
	return found
}

func docketNext(env docketEnv, args []string) error {
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	all := fs.Bool("all", false, "")
	jsonOutput := fs.Bool("json", false, "")
	if err := parseDocketFlags(fs, args); err != nil {
		return err
	}
	d, err := env.store.Read()
	if err != nil {
		return err
	}
	result := env.waiting()
	sessions := make([]nextSession, 0, len(result.Sessions))
	seen := map[string]bool{}
	for _, waiting := range result.Sessions {
		// The docket belongs to this computer; a remote session has its group's priority.
		id := ""
		if waiting.Host == "" {
			id = waiting.ID
			seen[id] = true
			// One that was hidden and is here now was restored by hand.
			if entry := d.Sessions[id]; entry != nil && entry.PostponedUntil != nil && entry.Hiding != docket.Hidden {
				continue
			}
		}
		sessions = append(sessions, nextSession{
			ID: waiting.ID, Title: waiting.Title, Host: waiting.Host, Profile: waiting.Profile,
			Priority: d.Priority(id, waiting.Group), Reason: waiting.Reason, Since: waiting.Since,
		})
	}
	listed := docketSessions(env.deck, d)
	for id, entry := range d.Sessions {
		if row, exists := listed[id]; !exists || row.Archived || entry.ReturnedAt == nil || seen[id] {
			continue
		}
		reason := "back from being postponed"
		if entry.Note != "" {
			reason += ": " + entry.Note
		}
		sessions = append(sessions, nextSession{
			ID: id, Title: entry.Title, Profile: entry.Profile, Priority: d.Priority(id, listed[id].Group),
			Reason: reason, Since: entry.ReturnedAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]
		if ra, rb := docket.Rank(a.Priority), docket.Rank(b.Priority); ra != rb {
			return ra < rb
		}
		// Longest waiting first; an unknown start goes last.
		at, bt := parseSince(a.Since), parseSince(b.Since)
		if !at.Equal(bt) {
			return !at.IsZero() && (bt.IsZero() || at.Before(bt))
		}
		return a.ID < b.ID
	})
	total := len(sessions)
	if !*all && total > 1 {
		sessions = sessions[:1]
	}
	if *jsonOutput {
		return json.NewEncoder(env.out).Encode(map[string]any{"count": total, "sessions": sessions, "errors": result.Errors})
	}
	for _, failure := range result.Errors {
		name := failure.Host
		if name == "" {
			name = "profile " + failure.Profile
		}
		fmt.Fprintf(env.out, "Could not ask %s (%s).\n", name, failure.Error)
	}
	if total == 0 {
		fmt.Fprintln(env.out, "Nothing needs you now.")
		return nil
	}
	for _, next := range sessions {
		where := ""
		if next.Host != "" {
			where = " on " + next.Host
		}
		fmt.Fprintf(env.out, "%-3s %s%s\n    %s\n    %s\n", priorityLabel(next.Priority), next.Title, where, next.Reason, next.openCommand(env.profile))
	}
	if more := total - len(sessions); more > 0 {
		fmt.Fprintf(env.out, "%d more. Add --all to list them.\n", more)
	}
	return nil
}

func parseSince(text string) time.Time {
	when, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return when
}

func priorityLabel(priority *int) string {
	if priority == nil {
		return "-"
	}
	return "P" + strconv.Itoa(*priority)
}

func docketPriority(env docketEnv, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return docketUsageError("priority")
	}
	target, err := env.resolve(args[0])
	if err != nil {
		return err
	}
	if len(args) == 1 {
		d, err := env.store.Read()
		if err != nil {
			return err
		}
		fmt.Fprintf(env.out, "%s %s\n", priorityLabel(d.Priority(target.ID, target.Group)), target.Title)
		return nil
	}
	var priority *int
	if !strings.EqualFold(args[1], "off") {
		value, err := docket.ParsePriority(args[1])
		if err != nil {
			return err
		}
		priority = &value
	}
	if err := env.update(func(d *docket.Docket) error {
		d.Entry(target.ID, env.profile, target.Title).Priority = priority
		priority = d.Priority(target.ID, target.Group)
		return nil
	}); err != nil {
		return err
	}
	if priority == nil {
		fmt.Fprintf(env.out, "%s has no priority now.\n", target.Title)
	} else {
		fmt.Fprintf(env.out, "%s is now %s.\n", target.Title, priorityLabel(priority))
	}
	return nil
}

func docketPostpone(env docketEnv, args []string) error {
	fs := flag.NewFlagSet("postpone", flag.ContinueOnError)
	note := fs.String("note", "", "")
	if err := parseDocketFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return docketUsageError("postpone")
	}
	target, err := env.resolve(fs.Arg(0))
	if err != nil {
		return err
	}
	when := strings.Join(fs.Args()[1:], " ")
	now := env.now()
	if strings.EqualFold(when, "off") {
		if err := env.update(func(d *docket.Docket) error {
			entry := d.Sessions[target.ID]
			if entry == nil || entry.PostponedUntil == nil {
				return fmt.Errorf("%s is not postponed", target.Title)
			}
			entry.PostponedUntil = &now
			return nil
		}); err != nil {
			return err
		}
		line, err := env.ticker().Session(target.ID)
		fmt.Fprintln(env.out, line)
		return err
	}
	until, err := docket.ParseWhen(when, now)
	if err != nil {
		return err
	}
	if !target.Resumable {
		return fmt.Errorf("%s cannot be postponed: that stops the session, and this %s session has no saved conversation to continue",
			target.Title, target.Tool)
	}
	busy := ""
	if err := env.update(func(d *docket.Docket) error {
		// Ask again under the lock: the timer can have hidden it meanwhile.
		state, err := env.deck.State(env.profile, target.ID)
		if err != nil {
			return err
		}
		if state.Busy != "" {
			busy = " (" + state.Busy + ")"
		}
		d.Entry(target.ID, env.profile, target.Title).Postpone(until, strings.TrimSpace(*note), state.Archived)
		return nil
	}); err != nil {
		return err
	}
	env.warnWithoutTimer()
	// Hiding stops the session, and with it any command running inside it. The
	// timer hides the caller's own session after its turn ends.
	line := ""
	if target.ID != os.Getenv("AGENTDECK_INSTANCE_ID") {
		if line, err = env.ticker().Session(target.ID); err != nil {
			return err
		}
	}
	d, err := env.store.Read()
	if err != nil {
		return err
	}
	if entry := d.Sessions[target.ID]; entry != nil && entry.Hiding == docket.Hidden {
		fmt.Fprintf(env.out, "%s is hidden until %s.\n", target.Title, formatDocketTime(until))
		return nil
	}
	if line != "" {
		fmt.Fprintln(env.out, line)
	}
	fmt.Fprintf(env.out, "%s returns %s. It is hidden within a minute after its work ends%s.\n", target.Title, formatDocketTime(until), busy)
	return nil
}

func docketTransfer(env docketEnv, args []string) error {
	if len(args) != 2 {
		return docketUsageError("docket")
	}
	from, err := env.resolve(args[0])
	if err != nil {
		return err
	}
	to, err := env.resolve(args[1])
	if err != nil {
		return err
	}
	moved := false
	if err := env.update(func(d *docket.Docket) error {
		moved = d.Transfer(from.ID, to.ID, env.profile, to.Title)
		return nil
	}); err != nil {
		return err
	}
	if !moved {
		fmt.Fprintf(env.out, "The docket has nothing for %s.\n", from.Title)
		return nil
	}
	fmt.Fprintf(env.out, "%s takes over the docket entry of %s.\n", to.Title, from.Title)
	return nil
}

func docketRepeat(env docketEnv, args []string) error {
	if len(args) == 0 {
		return docketRepeatList(env)
	}
	verb := args[0]
	switch verb {
	case "list":
		return docketRepeatList(env)
	case "pause", "resume", "skip", "run", "remove":
		if len(args) != 2 {
			return docketUsageError("repeat")
		}
		id, err := strconv.Atoi(args[1])
		if err != nil {
			return docket.ErrRepeatNotFound
		}
		return docketRepeatChange(env, verb, id)
	}
	if len(args) != 3 {
		return docketUsageError("repeat")
	}
	target, err := env.resolve(args[0])
	if err != nil {
		return err
	}
	var added docket.Repeat
	if err := env.update(func(d *docket.Docket) error {
		repeat, err := d.AddRepeat(env.profile, target.ID, target.Title, args[1], args[2], env.now())
		if err == nil {
			added = *repeat
		}
		return err
	}); err != nil {
		return err
	}
	fmt.Fprintf(env.out, "Repeat %d for %s, next %s.\n", added.ID, target.Title, formatDocketTime(added.NextRun))
	env.warnWithoutTimer()
	return nil
}

func docketRepeatChange(env docketEnv, verb string, id int) error {
	return env.update(func(d *docket.Docket) error {
		repeat, err := d.Repeat(id)
		if err != nil {
			return err
		}
		if verb == "remove" {
			fmt.Fprintf(env.out, "Removed repeat %d for %s.\n", id, repeat.Title)
			return d.RemoveRepeat(id)
		}
		schedule, err := docket.ParseSchedule(repeat.Schedule)
		if err != nil {
			return err
		}
		switch verb {
		case "pause":
			repeat.Paused = true
			fmt.Fprintf(env.out, "Paused repeat %d for %s.\n", id, repeat.Title)
		case "resume":
			repeat.Paused, repeat.NextRun = false, schedule.Next(env.now())
			fmt.Fprintf(env.out, "Resumed repeat %d, next %s.\n", id, formatDocketTime(repeat.NextRun))
		case "skip":
			// An overdue run is the one to leave out.
			if now := env.now(); repeat.NextRun.Before(now) {
				repeat.NextRun = now
			}
			repeat.NextRun = schedule.Next(repeat.NextRun)
			fmt.Fprintf(env.out, "Skipped one run of repeat %d, next %s.\n", id, formatDocketTime(repeat.NextRun))
		case "run":
			run := d.RunRepeat(repeat, env.deck, env.now())
			fmt.Fprintf(env.out, "Repeat %d for %s: %s\n", id, repeat.Title, run.Result)
		}
		return nil
	})
}

func formatDocketTime(when time.Time) string { return when.Local().Format("Mon Jan 2 15:04") }

func docketRepeatList(env docketEnv) error {
	d, err := env.store.Read()
	if err != nil {
		return err
	}
	if len(d.Repeats) == 0 {
		fmt.Fprintln(env.out, "No repeats.")
		return nil
	}
	printRepeats(env.out, d.Repeats)
	return nil
}

func printRepeats(out io.Writer, repeats []*docket.Repeat) {
	for _, repeat := range repeats {
		next := "next " + formatDocketTime(repeat.NextRun)
		if repeat.Paused {
			next = "paused"
		}
		fmt.Fprintf(out, "%d  %s  %s, %s\n", repeat.ID, repeat.Title, repeat.Schedule, next)
		if last := repeat.LastRun(); last != nil {
			fmt.Fprintf(out, "   last %s: %s\n", formatDocketTime(last.At), last.Result)
		}
	}
}

func docketList(env docketEnv, args []string) error {
	fs := flag.NewFlagSet("docket", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, "")
	if err := parseDocketFlags(fs, args); err != nil {
		return err
	}
	d, err := env.store.Read()
	if err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(env.out).Encode(d)
	}
	listed := docketSessions(env.deck, d)
	ids := make([]string, 0, len(listed))
	for id := range listed {
		ids = append(ids, id)
	}
	priority := func(id string) *int { return d.Priority(id, listed[id].Group) }
	sort.Slice(ids, func(i, j int) bool {
		if a, b := docket.Rank(priority(ids[i])), docket.Rank(priority(ids[j])); a != b {
			return a < b
		}
		return d.Sessions[ids[i]].Title < d.Sessions[ids[j]].Title
	})
	for _, id := range ids {
		entry := d.Sessions[id]
		detail := ""
		if entry.PostponedUntil != nil {
			detail = "  postponed until " + formatDocketTime(*entry.PostponedUntil)
		}
		if entry.ReturnedAt != nil {
			detail = "  returned " + formatDocketTime(*entry.ReturnedAt)
		}
		if entry.Note != "" {
			detail += "  (" + entry.Note + ")"
		}
		fmt.Fprintf(env.out, "%-3s %s%s\n", priorityLabel(priority(id)), entry.Title, detail)
	}
	if len(d.Repeats) > 0 {
		fmt.Fprintln(env.out, "\nRepeats:")
		printRepeats(env.out, d.Repeats)
	}
	if len(ids)+len(d.Repeats) == 0 {
		fmt.Fprintln(env.out, "The docket is empty.")
	}
	return nil
}

// cliDeck drives Agent Deck through its own commands, so the docket starts and
// sends exactly as a person typing them would. Only the archive runs in this
// process, because it must check that the session is idle right before it stops.
type cliDeck struct{ self string }

func (deck cliDeck) run(stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), docketCallWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, deck.self, args...) //nolint:gosec // G204: our own binary, fixed verbs
	cmd.Env = childenv.ForSelfReexec()
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(errOut.String())
		if message == "" {
			message = strings.TrimSpace(out.String())
		}
		return nil, fmt.Errorf("%w: %s", err, message)
	}
	return out.Bytes(), nil
}

func (deck cliDeck) Sessions(profile string) (map[string]docket.Session, error) {
	instances, err := loadSessionInstances(profile)
	if err != nil {
		return nil, docketProfileError(err)
	}
	sessions := make(map[string]docket.Session, len(instances))
	for _, inst := range instances {
		sessions[inst.ID] = docket.Session{
			Title: inst.Title, Group: inst.GroupPath, Archived: inst.IsArchived(), ReplacedBy: inst.SupersededByThreadSafe(),
		}
	}
	return sessions, nil
}

func (deck cliDeck) ProfileOf(id string) (string, error) {
	profiles, err := session.ListProfiles()
	if err != nil {
		return "", err
	}
	var unread error
	for _, profile := range profiles {
		instances, err := loadSessionInstances(profile)
		if err != nil {
			unread = err
		} else if instanceByID(instances, id) != nil {
			return profile, nil
		}
	}
	return "", unread
}

func (deck cliDeck) State(profile, id string) (docket.State, error) {
	storage, inst, err := openDocketSession(profile, id)
	if err != nil {
		return docket.State{}, err
	}
	defer func() { _ = storage.Close() }()
	state, err := liveDocketState(storage, inst)
	if len(state.Queued) > 0 {
		// A delivery worker that died in a restart would leave its prompt
		// waiting, and hold the session back, for ever.
		sendqueue.KickWorkers(profile, sendQueueDir(storage), id)
	}
	return state, err
}

// docketProfileError reports a removed profile as its sessions being gone.
func docketProfileError(err error) error {
	if errors.Is(err, session.ErrUnknownProfile) {
		return docket.ErrSessionGone
	}
	return err
}

// openDocketSession loads one session. The caller closes the storage.
func openDocketSession(profile, id string) (*session.Storage, *session.Instance, error) {
	storage, instances, _, err := loadSessionData(profile)
	if err != nil {
		return nil, nil, docketProfileError(err)
	}
	// As -p does: a profile can keep its conversations in its own directory.
	// Not before the open, which exits when the selected profile is missing.
	_ = os.Setenv("AGENTDECK_PROFILE", profile)
	inst := instanceByID(instances, id)
	if inst == nil {
		_ = storage.Close()
		return nil, nil, docket.ErrSessionGone
	}
	return storage, inst, nil
}

func liveDocketState(storage *session.Storage, inst *session.Instance) (docket.State, error) {
	if inst.IsArchived() {
		return docket.State{Archived: true, Stopped: true}, nil
	}
	refreshLiveStatus([]*session.Instance{inst})
	panes, live := 0, 0
	if pane := inst.GetTmuxSession(); pane != nil {
		exists, err := pane.ProbeExists()
		if exists && err == nil {
			panes, live, err = pane.Panes()
		}
		if err != nil {
			return docket.State{}, fmt.Errorf("asking tmux: %w", err)
		}
	}
	state := docket.State{
		Stopped: live == 0 && inst.GetStatusThreadSafe() != session.StatusQueued,
		SeenAt:  inst.GetLastAccessedAtThreadSafe(),
	}
	var blockers []string
	if !state.Stopped {
		blockers = inst.IdleBlockers()
		if slices.Contains(blockers, "client attached") {
			state.SeenAt = time.Now()
		}
	}
	// Read last, to keep the time before an archive that follows short.
	sends, err := sendqueue.List(sendQueueDir(storage), inst.ID)
	if err != nil {
		return docket.State{}, fmt.Errorf("reading the queued prompts: %w", err)
	}
	for _, send := range sends {
		if send.State == sendqueue.StateQueued || send.State == sendqueue.StateTyping {
			state.Queued = append(state.Queued, strings.TrimPrefix(send.Key, sendIdempotencyKeyPrefix))
		}
	}
	switch {
	case !inst.CanReopenConversation():
		state.Busy = "no saved conversation"
	case len(state.Queued) > 0:
		state.Busy = "queued prompt"
	default:
		state.Busy = busyReason(blockers)
		if state.Busy == "" && panes > 1 {
			// It can have work of its own, and in front it hides the agent's prompt.
			state.Busy = "another window is open"
		}
	}
	return state, nil
}

// promptReplaced are the states in which an agent shows a question or an error
// where its prompt was.
var promptReplaced = []string{
	"dialog open", "substate " + string(session.SubstateInteractiveMenu), "substate " + string(session.SubstateUsageLimit),
	"substate " + string(session.SubstateModelLimit), "substate " + string(session.SubstateModelUnavailable),
	"substate " + string(session.SubstateAuth401), "substate " + string(session.SubstateAccountBlocked),
	"substate " + string(session.SubstateProcessExited), "substate " + string(session.SubstateUnknownExit),
}

// busyReason picks what stopping a session would lose from everything that
// keeps it from being idle at an empty prompt. An attached terminal, an open
// question and the agent's own timers do not stop a postponement, because the
// owner asked for it.
func busyReason(blockers []string) string {
	for _, blocker := range blockers {
		switch blocker {
		case "client attached", "dialog open", "transcript unknown", "transcript unreadable",
			"cron", "scheduled wake-up", "monitor":
			continue
		case "no composer":
			// Without a known reason, the prompt and its draft can be out of
			// view, for example behind another tmux window.
			if slices.ContainsFunc(promptReplaced, func(reason string) bool { return slices.Contains(blockers, reason) }) {
				continue
			}
		}
		if strings.HasPrefix(blocker, "substate ") && blocker != "substate "+string(session.SubstateRunning) {
			continue
		}
		if status, ok := strings.CutPrefix(blocker, "status "); ok {
			switch session.Status(status) {
			case session.StatusRunning, session.StatusStarting, session.StatusQueued:
			default:
				continue
			}
		}
		return blocker
	}
	return ""
}

// Archive holds the locks that a send and a Codex prompt take, from the last
// check until the session is stopped, so no prompt is lost in between.
func (deck cliDeck) Archive(profile, id string) error {
	storage, inst, err := openDocketSession(profile, id)
	if err != nil {
		return err
	}
	defer func() { _ = storage.Close() }()
	// Codex's lock first, as a send to Codex does.
	if session.IsCodexCompatible(inst.Tool) {
		adoptLiveCodexIdentity(storage, inst)
		accepting, err := session.AcquireCodexAcceptanceLock(inst.CodexSessionID, docketSendLockWait)
		if err != nil {
			return fmt.Errorf("%w: Codex is taking a prompt", docket.ErrBusy)
		}
		defer accepting.Release()
	}
	typing, err := session.AcquireSendLock(id, docketSendLockWait)
	if err != nil {
		return fmt.Errorf("%w: a prompt is being typed", docket.ErrBusy)
	}
	defer typing.Release()
	state, err := liveDocketState(storage, inst)
	if err != nil || state.Archived {
		return err
	}
	if state.Busy != "" {
		return fmt.Errorf("%w: %s", docket.ErrBusy, state.Busy)
	}
	return archiveSession(storage, inst)
}

func (deck cliDeck) Unarchive(profile, id string) error {
	_, err := deck.run("", "-p", profile, "session", "unarchive", id, "--json")
	return err
}

func (deck cliDeck) Start(profile, id string) error {
	storage, inst, err := openDocketSession(profile, id)
	if err != nil {
		return err
	}
	_ = storage.Close()
	if !inst.CanReopenConversation() {
		return errors.New("its saved conversation was not found")
	}
	_, err = deck.run("", "-p", profile, "session", "restart", id, "--if-stopped", "--json")
	return err
}

func (deck cliDeck) Send(profile, id, text, key string) error {
	_, err := deck.run(text, "-p", profile, "session", "send", id, "--queue", "--idempotency-key", key,
		"--message-file", "-", "--require-input-prompt", "--no-tag", "--json", "--source", session.DocketSource)
	return err
}
