// Package docket decides which session deserves attention and when: each
// session's priority, postponed sessions that return later, and prompts that
// repeat on a schedule. It keeps its own file, so Agent Deck's session
// database stays compatible with upstream.
package docket

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/atomicfile"
)

const (
	// FileName is the docket's file inside the agent-deck data directory.
	FileName    = "docket.json"
	fileVersion = 1
	// historyLimit is how many past runs a repeat keeps.
	historyLimit = 20
	// lowestPriority is the largest priority number (P3).
	lowestPriority = 3
	// unsetPriority is how a session without a priority ranks: like P2, so
	// P3 means "less important than everything I have not looked at".
	unsetPriority = 2
)

// Entry is what the docket knows about one session.
type Entry struct {
	Profile string `json:"profile"`
	Title   string `json:"title"`
	// Priority is 0 to 3 (P0 is the most urgent); absent when unset.
	Priority *int `json:"priority,omitempty"`
	// PostponedUntil is when the session returns; absent when not postponed.
	PostponedUntil *time.Time `json:"postponed_until,omitempty"`
	Hiding         Hiding     `json:"hiding,omitempty"`
	Note           string     `json:"note,omitempty"`
	// ReturnedAt is when a postponed session came back, until someone looks at it.
	ReturnedAt *time.Time `json:"returned_at,omitempty"`
	// Reopen is how many attempts are left to start its agent again.
	Reopen int `json:"reopen,omitempty"`
}

// Hiding is how far the docket got with archiving a postponed session. It
// tells the docket's own archive from one the owner made by hand.
type Hiding string

const (
	// HidingStarted is saved before the archive, whose outcome a crash or a
	// timeout can leave unknown.
	HidingStarted Hiding = "started"
	// Hidden means the archive was seen to be in place.
	Hidden Hiding = "hidden"
)

func (e Entry) empty() bool {
	return e.Priority == nil && e.PostponedUntil == nil && e.ReturnedAt == nil
}

// Run is one past run of a repeat.
type Run struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"`
}

// Repeat sends a prompt to a session on a schedule.
type Repeat struct {
	ID        int       `json:"id"`
	Profile   string    `json:"profile"`
	SessionID string    `json:"session_id"`
	Title     string    `json:"title"`
	Schedule  string    `json:"schedule"`
	Prompt    string    `json:"prompt"`
	Paused    bool      `json:"paused"`
	NextRun   time.Time `json:"next_run"`
	History   []Run     `json:"history"`
}

func (r *Repeat) record(run Run) {
	r.History = append(r.History, run)
	if extra := len(r.History) - historyLimit; extra > 0 {
		r.History = slices.Delete(r.History, 0, extra)
	}
}

// LastRun is the most recent run, or nil.
func (r Repeat) LastRun() *Run {
	if len(r.History) == 0 {
		return nil
	}
	return &r.History[len(r.History)-1]
}

// Docket is the whole file.
type Docket struct {
	Version  int               `json:"version"`
	NextID   int               `json:"next_id"`
	Sessions map[string]*Entry `json:"sessions"`
	Repeats  []*Repeat         `json:"repeats"`
}

// Errors callers branch on.
var (
	ErrNewerVersion   = errors.New("the docket was written by a newer version; update this one to change it")
	ErrRepeatNotFound = errors.New("no repeat has that number; run repeat list")
)

// Store is the docket on disk.
type Store struct{ dir string }

// NewStore returns the docket kept in dir, the agent-deck data directory.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Path is the docket file.
func (s *Store) Path() string { return filepath.Join(s.dir, FileName) }

// Read loads the docket; a missing file is an empty docket.
func (s *Store) Read() (*Docket, error) {
	d := &Docket{Version: fileVersion, NextID: 1}
	data, err := os.ReadFile(s.Path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading the docket: %w", err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, d); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", s.Path(), err)
		}
	}
	if d.Sessions == nil {
		d.Sessions = map[string]*Entry{}
	}
	return d, nil
}

// write saves the docket. The caller holds the lock.
func (s *Store) write(d *Docket) error {
	if d.Version > fileVersion {
		return ErrNewerVersion
	}
	for id, entry := range d.Sessions {
		if entry.empty() {
			delete(d.Sessions, id)
		}
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the docket: %w", err)
	}
	if err := atomicfile.WriteFileDurable(s.Path(), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing the docket: %w", err)
	}
	return nil
}

// Entry returns the session's entry, adding an empty one when needed. An
// entry that stays empty is dropped on save.
func (d *Docket) Entry(id, profile, title string) *Entry {
	entry := d.Sessions[id]
	if entry == nil {
		entry = &Entry{}
		d.Sessions[id] = entry
	}
	entry.Profile, entry.Title = profile, title
	return entry
}

// Priority is the session's own priority or else the one its group is named
// after ("p0", "work/p1"). It is nil when neither says anything.
func (d *Docket) Priority(id, group string) *int {
	if entry := d.Sessions[id]; entry != nil && entry.Priority != nil {
		return entry.Priority
	}
	for _, name := range strings.Split(group, "/") {
		// A group called "2" is not a priority.
		if priority, err := ParsePriority(name); err == nil && len(name) == 2 {
			return &priority
		}
	}
	return nil
}

// Rank orders priorities; lower comes first.
func Rank(priority *int) int {
	if priority == nil {
		return unsetPriority
	}
	return *priority
}

// Repeat finds a repeat by its number.
func (d *Docket) Repeat(id int) (*Repeat, error) {
	for _, repeat := range d.Repeats {
		if repeat.ID == id {
			return repeat, nil
		}
	}
	return nil, ErrRepeatNotFound
}

// AddRepeat validates and appends a repeat.
func (d *Docket) AddRepeat(profile, sessionID, title, schedule, prompt string, now time.Time) (*Repeat, error) {
	parsed, err := ParseSchedule(schedule)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("the prompt is empty")
	}
	repeat := &Repeat{
		ID: d.NextID, Profile: profile, SessionID: sessionID, Title: title,
		Schedule: strings.ToLower(strings.Join(strings.Fields(schedule), " ")),
		Prompt:   prompt, NextRun: parsed.Next(now), History: []Run{},
	}
	d.NextID++
	d.Repeats = append(d.Repeats, repeat)
	return repeat, nil
}

// RemoveRepeat deletes a repeat.
func (d *Docket) RemoveRepeat(id int) error {
	if _, err := d.Repeat(id); err != nil {
		return err
	}
	d.Repeats = slices.DeleteFunc(d.Repeats, func(r *Repeat) bool { return r.ID == id })
	return nil
}

// ParsePriority reads p0 to p3 (or 0 to 3).
func ParsePriority(text string) (int, error) {
	digit := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(text)), "p")
	if len(digit) == 1 && digit[0] >= '0' && digit[0] <= '0'+lowestPriority {
		return int(digit[0] - '0'), nil
	}
	return 0, fmt.Errorf("priority must be p0, p1, p2 or p3, not %q", text)
}

// Update runs fn on the docket and saves it. The caller holds the lock.
func (s *Store) Update(fn func(d *Docket) error) error {
	d, err := s.Read()
	if err != nil {
		return err
	}
	if err := fn(d); err != nil {
		return err
	}
	return s.write(d)
}

// Postpone hides the entry's session until the given time. The next tick
// hides it, once its agent has finished its turn. An archived session is out of
// sight already, so the docket only has to bring it back.
func (e *Entry) Postpone(until time.Time, note string, archived bool) {
	*e = Entry{Profile: e.Profile, Title: e.Title, Priority: e.Priority, PostponedUntil: &until, Note: note}
	if archived {
		e.Hiding = Hidden
	}
}

// settle forgets a postponement or return that is over.
func (e *Entry) settle() {
	*e = Entry{Profile: e.Profile, Title: e.Title, Priority: e.Priority}
}

// Transfer hands everything the docket knows about a session to the session
// that replaces it, and reports whether there was anything. What the
// replacement already has stays. A session the docket had hidden was brought
// back by whoever replaced it, so its postponement ends.
func (d *Docket) Transfer(from, to, profile, title string) bool {
	if from == to {
		return false
	}
	moved := false
	if old := d.Sessions[from]; old != nil {
		delete(d.Sessions, from)
		target := d.Entry(to, profile, title)
		if target.Priority == nil {
			target.Priority = old.Priority
		}
		if target.PostponedUntil == nil && target.ReturnedAt == nil && old.Hiding == "" {
			target.PostponedUntil, target.ReturnedAt, target.Note = old.PostponedUntil, old.ReturnedAt, old.Note
		}
		moved = true
	}
	for _, repeat := range d.Repeats {
		if repeat.SessionID == from {
			repeat.Profile, repeat.SessionID, repeat.Title = profile, to, title
			moved = true
		}
	}
	return moved
}
