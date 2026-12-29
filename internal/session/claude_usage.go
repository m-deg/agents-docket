package session

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/quota"
)

// claudeUsageLockWait bounds how long one status line waits for another. A
// report that gives up comes again with the session's next redraw.
const claudeUsageLockWait = time.Second

// ClaudeUsageReport is what one status line said about an account's usage.
//
// Claude shows the numbers of the session's last reply and repeats them with
// every redraw. By then another session may have used more, or the folder may
// have been signed in to another account. So only numbers that the session has
// not reported before are news.
type ClaudeUsageReport struct {
	Reading quota.Snapshot
	// Previous is the session's report before this one. It is empty when it had
	// no numbers, and nil when it is unknown.
	Previous *quota.Snapshot
}

// claudeUsageStore returns where the usage of the account signed in at slot is
// kept. Several slots can be signed in to one account, and a slot to another
// account later, so the account's ID names it, or the slot when it has none.
func claudeUsageStore(slot ClaudeAccountSlot) (*quota.Store, error) {
	return quota.NewStore(cmp.Or(claudeAccountUUID(slot.ConfigDir), slot.Name))
}

// ClaudeUsage returns what all sessions of the account signed in at slot have
// reported about its usage.
func ClaudeUsage(slot ClaudeAccountSlot) quota.Snapshot {
	store, err := claudeUsageStore(slot)
	if err != nil {
		return quota.Snapshot{}
	}
	return savedClaudeUsage(store)
}

// SaveClaudeUsage adds a report to the usage of the account signed in at slot.
// The slot's own cache gets a copy for the displays that read it.
func SaveClaudeUsage(slot ClaudeAccountSlot, report ClaudeUsageReport, now time.Time) error {
	account, err := claudeUsageStore(slot)
	if err != nil {
		return err
	}
	// Taking the lock would create the directory readable by everyone.
	if err := os.MkdirAll(account.Dir(), 0o700); err != nil {
		return fmt.Errorf("creating quota cache dir: %w", err)
	}
	lock, err := AcquireConfigFileLockTimeout(filepath.Join(account.Dir(), quota.ProviderClaude+".json"), claudeUsageLockWait)
	if err != nil {
		return err
	}
	defer lock.Release()
	usage := report.Reading
	usage.Windows = report.addTo(savedClaudeUsage(account).Windows, now)
	if len(usage.Windows) == 0 {
		return nil
	}
	if err := account.Save(usage); err != nil {
		return err
	}
	slotCache, err := quota.NewStore(slot.Name)
	if err != nil {
		return err
	}
	return slotCache.Save(usage)
}

// addTo returns the account's limits with the news in the report.
func (r ClaudeUsageReport) addTo(limits []quota.Window, now time.Time) []quota.Window {
	if r.Previous != nil && r.Repeats(*r.Previous) {
		return limits
	}
	for _, w := range r.Reading.Windows {
		i := slices.IndexFunc(limits, func(l quota.Window) bool { return l.Kind == w.Kind })
		switch {
		case i < 0:
			limits = append(limits, w)
		case !w.Expired(now) && r.isNewer(w, limits[i], now):
			limits[i] = w
		}
	}
	slices.SortFunc(limits, func(a, b quota.Window) int { return cmp.Compare(a.Kind, b.Kind) })
	return limits
}

// Repeats reports whether an earlier report had all of these numbers.
func (r ClaudeUsageReport) Repeats(earlier quota.Snapshot) bool {
	return !slices.ContainsFunc(r.Reading.Windows, func(w quota.Window) bool {
		return !slices.ContainsFunc(earlier.Windows, func(e quota.Window) bool {
			return sameLimit(e, w) && e.UsedPercentage == w.UsedPercentage
		})
	})
}

// isNewer reports whether w is newer than the saved number of its limit. Usage
// only grows until a limit resets, so that is the higher number: a session can
// report its last reply an hour late. Only a session whose own number fell
// shows that the limit was raised, and only one that had other numbers before
// shows that the limit started over early. The record of a session leaves out
// the spend limit, so there the last report counts.
func (r ClaudeUsageReport) isNewer(w, saved quota.Window, now time.Time) bool {
	switch {
	case w.Kind == quota.WindowSpendLimit, sameLimit(saved, w) && w.UsedPercentage > saved.UsedPercentage:
		return true
	case r.Previous == nil:
		return false
	case !sameLimit(saved, w):
		return saved.Expired(now) || len(r.Previous.Windows) > 0
	}
	return slices.ContainsFunc(r.Previous.Windows, func(p quota.Window) bool {
		return sameLimit(p, w) && p.UsedPercentage > w.UsedPercentage
	})
}

// sameLimit reports whether two numbers are about one limit, from the same
// start to the same reset.
func sameLimit(a, b quota.Window) bool {
	if a.ResetsAt == nil || b.ResetsAt == nil {
		return a.Kind == b.Kind && a.ResetsAt == b.ResetsAt
	}
	return a.Kind == b.Kind && *a.ResetsAt == *b.ResetsAt
}

// savedClaudeUsage returns the reading saved in store, or an empty one.
func savedClaudeUsage(store *quota.Store) quota.Snapshot {
	snapshots, _ := store.Load()
	i := slices.IndexFunc(snapshots, func(s quota.Snapshot) bool { return s.ID == quota.ProviderClaude })
	if i < 0 {
		return quota.Snapshot{}
	}
	return snapshots[i]
}
