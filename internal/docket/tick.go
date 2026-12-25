package docket

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Session is what Agent Deck's own list says about a session.
type Session struct {
	Title    string
	Group    string
	Archived bool
	// ReplacedBy is the session that Agent Deck continued this one in.
	ReplacedBy string
}

// State is a session's live state.
type State struct {
	Archived bool
	// Stopped: the session has no running process.
	Stopped bool
	// Busy says what stopping the session now would lose; empty when nothing.
	Busy string
	// SeenAt is when someone last had the session open.
	SeenAt time.Time
	// Queued are the keys of the prompts that still wait to be typed. A prompt
	// that was sent without a key has an empty one.
	Queued []string
}

// Errors a Deck returns for the docket to act on.
var (
	// ErrSessionGone means the session was removed from Agent Deck.
	ErrSessionGone = errors.New("the session no longer exists")
	// ErrBusy means that stopping the session now would lose something.
	ErrBusy = errors.New("the session is busy")
)

const (
	// lateLimit is how late a repeat still runs, after the computer was off.
	lateLimit = time.Hour
	// reopenTries is how often a returned session's agent is started.
	reopenTries = 3
)

// Deck is Agent Deck as the docket uses it.
type Deck interface {
	// Sessions lists a profile's sessions by ID.
	// Sessions returns ErrSessionGone for a profile that was removed.
	Sessions(profile string) (map[string]Session, error)
	// ProfileOf finds the profile that has the session now, or "".
	ProfileOf(id string) (string, error)
	// State returns ErrSessionGone for a session that was removed.
	State(profile, id string) (State, error)
	// Archive stops and hides the session, or returns ErrBusy. It checks
	// again right before it stops anything.
	Archive(profile, id string) error
	Unarchive(profile, id string) error
	// Start reopens a stopped session where its conversation left off.
	Start(profile, id string) error
	// Send queues the text under a key of its own. It is typed when the agent is idle.
	Send(profile, id, text, key string) error
}

// Locker runs fn while no other docket command or tick can change the file.
type Locker func(fn func() error) error

// Ticker applies what is due. It holds the lock for one session at a time, so
// a slow start does not block other docket commands.
type Ticker struct {
	Store *Store
	Deck  Deck
	Now   time.Time
	Lock  Locker
}

// apply runs fn on a fresh docket under the lock, and saves it when changed.
func (t Ticker) apply(fn func(d *Docket) (line string, changed bool, err error)) (line string, err error) {
	err = t.Lock(func() error {
		d, err := t.Store.Read()
		if err != nil {
			return err
		}
		if d.Version > fileVersion {
			return ErrNewerVersion
		}
		var changed bool
		if line, changed, err = fn(d); err != nil || !changed {
			return err
		}
		return t.Store.write(d)
	})
	return line, err
}

// All applies everything that is due, and returns one line per change. One
// session's failure is reported and retried on the next tick; it never stops
// the others.
func (t Ticker) All() (lines []string, err error) {
	add := func(line string, err error) error {
		if line != "" {
			lines = append(lines, line)
		}
		return err
	}
	d, err := t.Store.Read()
	if err != nil {
		return nil, err
	}
	for _, profile := range d.profiles() {
		if err := add(t.apply(func(d *Docket) (string, bool, error) {
			line, changed := d.follow(profile, t.Deck)
			return line, changed, nil
		})); err != nil {
			return lines, err
		}
	}
	// Following replacements can change the IDs.
	if d, err = t.Store.Read(); err != nil {
		return lines, err
	}
	for _, id := range d.sessionIDs() {
		if entry := d.Sessions[id]; entry.PostponedUntil == nil && entry.ReturnedAt == nil {
			continue
		}
		if err := add(t.Session(id)); err != nil {
			return lines, err
		}
	}
	for _, repeat := range d.Repeats {
		if !repeat.due(t.Now) {
			continue
		}
		if err := add(t.repeat(repeat.ID)); err != nil {
			return lines, err
		}
	}
	return lines, nil
}

// Session hides or returns one session, and returns a line when it did.
func (t Ticker) Session(id string) (line string, err error) {
	return t.apply(func(d *Docket) (string, bool, error) {
		entry := d.Sessions[id]
		if entry == nil {
			return "", false, nil
		}
		line, changed := tickSession(entry, id, t.Deck, t.Now, func() error { return t.Store.write(d) })
		return line, changed, nil
	})
}

func (t Ticker) repeat(id int) (line string, err error) {
	return t.apply(func(d *Docket) (string, bool, error) {
		repeat, err := d.Repeat(id)
		if err != nil || !repeat.due(t.Now) {
			// It was changed or removed since the list was read.
			return "", false, nil
		}
		schedule, err := ParseSchedule(repeat.Schedule)
		if err != nil {
			return fmt.Sprintf("repeat %d: %v", id, err), false, nil
		}
		due := repeat.NextRun
		// Save the next slot before sending, so a crash never sends a prompt twice.
		repeat.NextRun = schedule.Next(t.Now)
		if t.Now.Sub(due) > lateLimit {
			repeat.record(Run{At: t.Now, Result: "missed the run of " + due.Local().Format("Mon Jan 2 15:04")})
			return fmt.Sprintf("repeat %d for %s: %s", id, repeat.Title, repeat.LastRun().Result), true, nil
		}
		if err := t.Store.write(d); err != nil {
			return "", false, err
		}
		run := d.RunRepeat(repeat, t.Deck, t.Now)
		return fmt.Sprintf("repeat %d for %s: %s", id, repeat.Title, run.Result), true, nil
	})
}

func (r *Repeat) due(now time.Time) bool { return !r.Paused && !r.NextRun.After(now) }

func (d *Docket) sessionIDs() []string {
	ids := make([]string, 0, len(d.Sessions))
	for id := range d.Sessions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// profiles lists the Agent Deck profiles the docket has sessions in.
func (d *Docket) profiles() []string {
	var names []string
	for _, entry := range d.Sessions {
		names = append(names, entry.Profile)
	}
	for _, repeat := range d.Repeats {
		names = append(names, repeat.Profile)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// follow brings the docket in line with Agent Deck's list: it moves the data
// of replaced sessions to their successors, follows postponed sessions to
// another profile, drops removed ones and picks up new titles. A repeat looks
// for a session that is gone at its next run.
func (d *Docket) follow(profile string, deck Deck) (line string, changed bool) {
	sessions, err := deck.Sessions(profile)
	// An empty list is more likely a problem than every session being gone.
	complete := len(sessions) > 0
	if errors.Is(err, ErrSessionGone) {
		complete = true
	} else if err != nil {
		line = fmt.Sprintf("could not list the sessions of %s: %v", profile, err)
	}
	for id, session := range sessions {
		if to, title := successor(sessions, id); session.Archived && to != "" && d.Transfer(id, to, profile, title) {
			changed = true
		}
	}
	for _, id := range d.sessionIDs() {
		entry := d.Sessions[id]
		if entry.Profile != profile {
			continue
		}
		if session, exists := sessions[id]; exists {
			if entry.Title != session.Title {
				entry.Title, changed = session.Title, true
			}
			continue
		}
		moved, err := deck.ProfileOf(id)
		if err != nil {
			line = fmt.Sprintf("could not look for %s in the other profiles: %v", entry.Title, err)
			continue
		}
		switch {
		case moved != "":
			entry.Profile = moved
		case complete:
			delete(d.Sessions, id)
		default:
			continue
		}
		changed = true
	}
	for _, repeat := range d.Repeats {
		if session, exists := sessions[repeat.SessionID]; exists && repeat.Profile == profile && repeat.Title != session.Title {
			repeat.Title, changed = session.Title, true
		}
	}
	return line, changed
}

// successor is the open session at the end of id's replacements, if any.
func successor(sessions map[string]Session, id string) (to, title string) {
	seen := map[string]bool{id: true}
	for next := sessions[id].ReplacedBy; next != "" && !seen[next]; next = sessions[next].ReplacedBy {
		session, exists := sessions[next]
		if !exists {
			return "", ""
		}
		if !session.Archived {
			return next, session.Title
		}
		seen[next] = true
	}
	return "", ""
}

// tickSession applies what is due for one postponed or returned session. save
// writes the docket before a step whose outcome a crash could hide.
func tickSession(entry *Entry, id string, deck Deck, now time.Time, save func() error) (line string, changed bool) {
	state, err := deck.State(entry.Profile, id)
	if errors.Is(err, ErrSessionGone) {
		// follow drops it, unless the whole list looks wrong.
		return "", false
	}
	if err != nil {
		return fmt.Sprintf("%s: %v", entry.Title, err), false
	}
	if entry.PostponedUntil == nil {
		// A returned session needs no reminder once someone opened or archived
		// it. Agent Deck records visits in whole seconds.
		if entry.ReturnedAt == nil {
			return "", false
		}
		if state.Archived || !state.SeenAt.Before(entry.ReturnedAt.Truncate(time.Second)) {
			entry.settle()
			return "", true
		}
		if entry.Reopen > 0 && !state.Stopped {
			entry.Reopen = 0
			return "", true
		}
		if entry.Reopen > 0 {
			return reopen(entry, id, deck, save), true
		}
		return "", false
	}
	switch due := !entry.PostponedUntil.After(now); {
	case state.Archived && entry.Hiding == "":
		entry.settle()
		return entry.Title + " was archived by hand, so it stays archived", true
	case due:
		return bringBack(entry, id, state, deck, now, save), true
	case state.Archived && entry.Hiding == HidingStarted:
		entry.Hiding = Hidden
		return entry.Title + " is hidden until it is due", true
	case !state.Archived && entry.Hiding == Hidden:
		entry.settle()
		return entry.Title + " was restored by hand, so it is no longer postponed", true
	case !state.Archived && state.Busy == "":
		return hide(entry, id, deck, save)
	}
	return "", false
}

func hide(entry *Entry, id string, deck Deck, save func() error) (line string, changed bool) {
	entry.Hiding = HidingStarted
	if err := save(); err != nil {
		return fmt.Sprintf("%s could not be hidden: %v", entry.Title, err), false
	}
	if err := deck.Archive(entry.Profile, id); errors.Is(err, ErrBusy) {
		// Someone typed or sent something since the tick looked.
		entry.Hiding = ""
		return "", true
	} else if err != nil {
		// The archive can be in place all the same. The next tick looks.
		return fmt.Sprintf("%s could not be hidden: %v", entry.Title, err), false
	}
	entry.Hiding = Hidden
	return entry.Title + " is hidden until it is due", true
}

func bringBack(entry *Entry, id string, state State, deck Deck, now time.Time, save func() error) (line string) {
	if state.Archived {
		if err := deck.Unarchive(entry.Profile, id); err != nil {
			return fmt.Sprintf("%s could not return: %v", entry.Title, err)
		}
	}
	entry.PostponedUntil, entry.Hiding, entry.ReturnedAt = nil, "", &now
	if !state.Stopped {
		return entry.Title + " returned"
	}
	entry.Reopen = reopenTries
	return reopen(entry, id, deck, save)
}

// reopen starts a returned session's agent. The session is in the list from
// here on, whatever happens to its agent. The next tick tries again after a
// failure or a crash, but not for ever.
func reopen(entry *Entry, id string, deck Deck, save func() error) (line string) {
	entry.Reopen--
	if err := save(); err != nil {
		return fmt.Sprintf("%s returned, but the docket could not be saved: %v", entry.Title, err)
	}
	if err := deck.Start(entry.Profile, id); err != nil {
		return fmt.Sprintf("%s returned, but could not be reopened: %v", entry.Title, err)
	}
	entry.Reopen = 0
	return entry.Title + " returned"
}

// RunRepeat sends the repeat's prompt once and records what happened.
func (d *Docket) RunRepeat(repeat *Repeat, deck Deck, now time.Time) Run {
	run := Run{At: now, Result: d.sendRepeat(repeat, deck, now)}
	repeat.record(run)
	return run
}

func (d *Docket) sendRepeat(repeat *Repeat, deck Deck, now time.Time) (result string) {
	if entry := d.Sessions[repeat.SessionID]; entry != nil && entry.PostponedUntil != nil {
		return "skipped: the session is postponed"
	}
	state, err := deck.State(repeat.Profile, repeat.SessionID)
	if err != nil {
		profile, lookup := deck.ProfileOf(repeat.SessionID)
		switch {
		case lookup != nil:
			err = lookup
		case profile != "" && profile != repeat.Profile:
			repeat.Profile = profile
			state, err = deck.State(profile, repeat.SessionID)
		case errors.Is(err, ErrSessionGone):
			repeat.Paused = true
			return "paused: " + err.Error()
		}
	}
	if err != nil {
		return "failed: " + err.Error()
	}
	if state.Archived {
		return "skipped: the session is archived"
	}
	// Do not pile up prompts behind a session that has been busy since last
	// time. The key also finds a prompt that a crash kept out of the history.
	prefix := fmt.Sprintf("agentdocket-%d-", repeat.ID)
	if slices.ContainsFunc(state.Queued, func(key string) bool { return strings.HasPrefix(key, prefix) }) {
		return "skipped: the previous prompt is still waiting"
	}
	if state.Stopped {
		if err := deck.Start(repeat.Profile, repeat.SessionID); err != nil {
			return "failed to start the session: " + err.Error()
		}
	}
	if err := deck.Send(repeat.Profile, repeat.SessionID, repeat.Prompt, prefix+strconv.FormatInt(now.UnixNano(), 10)); err != nil {
		return "failed: " + err.Error()
	}
	return "queued"
}
