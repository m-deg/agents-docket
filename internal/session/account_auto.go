package session

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/quota"
)

// AutoAccount as [claude].default_account starts each new session on the
// signed-in account with the most usage left (#3792). An account slot that is
// itself named "auto" keeps meaning that slot.
const AutoAccount = "auto"

const (
	// autoTurnFiles and autoTurnTailBytes bound the transcript reads per
	// account: the account's latest turn is at the end of a recent file.
	autoTurnFiles     = 12
	autoTurnTailBytes = 1 << 20
)

// autoAccount is one signed-in Claude account a new session could start on.
type autoAccount struct {
	name  string // the slot, or "" for the login an inherit session uses
	slot  ClaudeAccountSlot
	uuid  string // the account signed in there, or "" when Claude has not recorded it
	known bool   // the account has reported its usage
	used  float64
	full  bool
}

// pickAutoAccount returns the account with the most usage left, or "" for
// inherit. An account's figure is its fuller window (5h or 7d), and a window
// past its reset counts as empty. The last reported figure is used however old
// it is, because a window only fills up until it resets. An account that has
// not reported yet comes after those with room, and an account that is full or
// was last refused for usage is skipped. Folders signed in to one account share
// its newest reading and its latest turn.
func pickAutoAccount(cfg *UserConfig, now time.Time) string {
	best := mostUsageLeft(autoAccounts(cfg, now))
	if best == nil {
		sessionLog.Warn("auto_account_none_has_room")
		return ""
	}
	return best.name
}

// mostUsageLeft returns the account to use, or nil when none has room.
func mostUsageLeft(accounts []autoAccount) *autoAccount {
	var best *autoAccount
	for _, account := range accounts {
		sessionLog.Debug("auto_account_candidate", slog.String("account", account.name),
			slog.Bool("known", account.known), slog.Float64("used_pct", account.used), slog.Bool("full", account.full))
		if account.full {
			continue
		}
		if best == nil || (account.known && (!best.known || account.used < best.used)) {
			best = &account
		}
	}
	return best
}

// autoAccounts lists the login an inherit session uses, unless a slot owns it,
// then every signed-in slot in name order.
func autoAccounts(cfg *UserConfig, now time.Time) []autoAccount {
	slots := ConfiguredClaudeAccountSlots(cfg)
	moves := transcriptMoves()
	inherited, _ := GetClaudeConfigDirSourceForInstance(&Instance{Tool: "claude"})
	feeds := ClaudeUsageFeedSlots(cfg)
	i := slices.IndexFunc(feeds, func(feed ClaudeAccountSlot) bool {
		return feed.ConfigDir == inherited && !slices.Contains(slots, feed)
	})
	var out []autoAccount
	add := func(name string, slot ClaudeAccountSlot) {
		out = append(out, autoAccount{name: name, slot: slot, uuid: claudeAccountUUID(slot.ConfigDir)})
	}
	if i >= 0 && claudeConfigDirHasPositiveLogin(inherited) {
		add("", feeds[i])
	}
	for _, slot := range slots {
		if claudeConfigDirHasPositiveLogin(slot.ConfigDir) {
			add(slot.Name, slot)
		}
	}
	for i := range out {
		var folders []ClaudeAccountSlot
		for _, other := range out {
			if out[i].sameAccount(other.slot.ConfigDir, other.uuid) {
				folders = append(folders, other.slot)
			}
		}
		out[i].read(folders, moves, now)
	}
	return out
}

// sameAccount reports whether dir, where uuid is signed in, uses this account.
// Several folders can be signed in to one account.
func (a *autoAccount) sameAccount(dir, uuid string) bool {
	return a.uuid != "" && a.uuid == uuid || realPathOrSelf(a.slot.ConfigDir) == realPathOrSelf(dir)
}

// read fills in the usage left from every folder signed in to the account.
func (a *autoAccount) read(folders []ClaudeAccountSlot, moves map[string]time.Time, now time.Time) {
	var resets map[quota.WindowKind]time.Time
	a.used, resets, a.known = reportedUsage(folders, now)
	a.full = a.used >= 100 || accountRefused(folders, a.uuid, resets, moves, now)
}

// reportedUsage returns the fuller window of the newest reading in folders,
// and when each window resets.
func reportedUsage(folders []ClaudeAccountSlot, now time.Time) (used float64, resets map[quota.WindowKind]time.Time, known bool) {
	var newest quota.Snapshot
	for _, folder := range folders {
		store, err := quota.NewStore(folder.Name)
		if err != nil {
			continue
		}
		snapshots, _ := store.Load()
		for _, snapshot := range snapshots {
			if snapshot.ID == quota.ProviderClaude && len(snapshot.Windows) > 0 && snapshot.UpdatedAt >= newest.UpdatedAt {
				newest = snapshot
			}
		}
	}
	resets = map[quota.WindowKind]time.Time{}
	for _, w := range newest.Windows {
		if w.Kind != quota.WindowFiveHour && w.Kind != quota.WindowSevenDay {
			continue
		}
		known = true
		if w.ResetsAt != nil {
			resets[w.Kind] = time.Unix(*w.ResetsAt, 0)
		}
		if !w.Expired(now) {
			used = max(used, w.UsedPercentage)
		}
	}
	return used, resets, known
}

// accountRefused reports whether the account's latest turn, in any session,
// was refused for usage and that refusal still holds. The reported figure is
// not enough: Claude has refused an account over its weekly limit while still
// reporting 43% used.
func accountRefused(folders []ClaudeAccountSlot, uuid string, resets map[quota.WindowKind]time.Time, moves map[string]time.Time, now time.Time) bool {
	turn, at, ok := latestAccountTurn(folders, uuid, moves, now)
	if !ok {
		return false
	}
	verdict := turn.limitVerdict()
	switch verdict.Kind {
	case SubstateAccountBlocked:
		return now.Sub(at) <= accountBlockedMaxAge
	case SubstateUsageLimit:
	default: // answered
		return false
	}
	kind, length := quota.WindowFiveHour, usageLimitMaxAge
	if strings.HasPrefix(verdict.Detail, "weekly") {
		kind, length = quota.WindowSevenDay, 7*24*time.Hour
	}
	// The window's own reset says when the refusal ends. Without one, or when
	// the refusal came after it, believe it as long as the rest of agent-deck.
	if reset, known := resets[kind]; known && at.Before(reset) {
		return now.Before(reset) && at.After(reset.Add(-length))
	}
	return now.Sub(at) <= usageLimitMaxAge
}

// latestAccountTurn returns the newest answer or limit refusal the account
// received in any of its sessions, and when.
func latestAccountTurn(folders []ClaudeAccountSlot, uuid string, moves map[string]time.Time, now time.Time) (latest transcriptRecord, at time.Time, ok bool) {
	type transcript struct {
		path     string
		modified time.Time
	}
	var files []transcript
	for _, folder := range folders {
		paths, _ := filepath.Glob(filepath.Join(folder.ConfigDir, "projects", "*", "*.jsonl"))
		for _, path := range paths {
			if info, err := os.Stat(path); err == nil {
				files = append(files, transcript{path, info.ModTime()})
			}
		}
	}
	slices.SortFunc(files, func(a, b transcript) int { return b.modified.Compare(a.modified) })
	for _, file := range files[:min(len(files), autoTurnFiles)] {
		if turn, when, found := lastTurnOfAccount(file.path, uuid, moves[realPathOrSelf(file.path)], now); found && when.After(at) {
			latest, at, ok = turn, when, true
		}
	}
	return latest, at, ok
}

// transcriptMoves returns when switch-account last copied each transcript into
// the account folder that holds it.
func transcriptMoves() map[string]time.Time {
	moves := map[string]time.Time{}
	root, err := runtimeDataPath("harness-switch")
	if err != nil {
		return moves
	}
	paths, _ := filepath.Glob(filepath.Join(root, "*.json"))
	for _, path := range paths {
		journal, err := loadSwitchJournal(path)
		if err != nil || journal == nil || (journal.State != switchCommitted && journal.State != switchCompleted) {
			continue
		}
		for _, installed := range append(journal.Installed, journal.Destination) {
			if key := realPathOrSelf(installed); journal.UpdatedAt.After(moves[key]) {
				moves[key] = journal.UpdatedAt
			}
		}
	}
	return moves
}

// lastTurnOfAccount reads the end of one transcript. Claude Code writes a
// session-owner row naming the account, and switch-account copies a
// conversation between accounts, so turns another account received are skipped.
// Claude Code writes no new row after such a copy, so every turn since movedAt
// counts. Turns without an owner row count too.
func lastTurnOfAccount(path, uuid string, movedAt, now time.Time) (last transcriptRecord, at time.Time, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return last, at, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return last, at, false
	}
	tail, err := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-autoTurnTailBytes), autoTurnTailBytes))
	if err != nil {
		return last, at, false
	}
	owner := ""
	for line := range bytes.Lines(tail) {
		if !bytes.Contains(line, assistantWord) && !bytes.Contains(line, []byte("session-owner")) {
			continue
		}
		var row struct {
			transcriptRecord
			AccountUUID string `json:"accountUuid"`
		}
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		if row.Type == "session-owner" {
			owner = row.AccountUUID
			continue
		}
		if !row.isAssistantTurn() {
			continue
		}
		// Other API errors, and one model's own cap, say nothing about the account.
		if row.IsAPIErrorMessage {
			if kind := row.limitVerdict().Kind; kind != SubstateUsageLimit && kind != SubstateAccountBlocked {
				continue
			}
		}
		when, err := time.Parse(time.RFC3339, strings.TrimSpace(row.Timestamp))
		if err != nil || when.After(now) {
			continue
		}
		moved := !movedAt.IsZero() && when.After(movedAt)
		if !moved && owner != "" && uuid != "" && owner != uuid {
			continue
		}
		last, at, ok = row.transcriptRecord, when, true
	}
	return last, at, ok
}

// claudeAccountUUID returns the ID of the account signed in at dir, or "".
// Claude keeps the implicit ~/.claude's settings beside it, at ~/.claude.json.
func claudeAccountUUID(dir string) string {
	for _, path := range claudeStateFiles(dir) {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var settings struct {
			OAuthAccount struct {
				AccountUUID string `json:"accountUuid"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(data, &settings) == nil && settings.OAuthAccount.AccountUUID != "" {
			return settings.OAuthAccount.AccountUUID
		}
	}
	return ""
}

// claudeStateFiles lists where Claude keeps the state of dir, with the account
// that is signed in there.
func claudeStateFiles(dir string) []string {
	files := []string{filepath.Join(dir, ".claude.json")}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(dir) == filepath.Join(home, ".claude") {
		files = append(files, filepath.Join(home, ".claude.json"))
	}
	return files
}

// claudeSignedOut reports whether Claude signed out in dir. That removes the
// account from its state, but leaves the credentials file. An API key in the
// state is a sign-in of its own.
func claudeSignedOut(dir string) bool {
	hasState := false
	for _, file := range claudeStateFiles(dir) {
		if jsonFileHasAnyKey(file, "oauthAccount", "primaryApiKey", "apiKeyHelper") {
			return false
		}
		_, err := os.Stat(file)
		hasState = hasState || err == nil
	}
	return hasState
}
