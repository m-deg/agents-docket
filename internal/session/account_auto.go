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
	known bool   // the account has reported its usage
	used  float64
	full  bool
}

// pickAutoAccount returns the account with the most usage left, or "" for
// inherit. An account's figure is its fuller window (5h or 7d), and a window
// past its reset counts as empty. The last reported figure is used however old
// it is, because a window only fills up until it resets. An account that has
// not reported yet comes after those with room, and an account that is full or
// was last refused for usage is skipped.
func pickAutoAccount(cfg *UserConfig, now time.Time) string {
	var best *autoAccount
	for _, account := range autoAccounts(cfg, now) {
		sessionLog.Debug("auto_account_candidate", slog.String("account", account.name),
			slog.Bool("known", account.known), slog.Float64("used_pct", account.used), slog.Bool("full", account.full))
		if account.full {
			continue
		}
		if best == nil || (account.known && (!best.known || account.used < best.used)) {
			best = &account
		}
	}
	if best == nil {
		sessionLog.Warn("auto_account_none_has_room")
		return ""
	}
	return best.name
}

// autoAccounts lists the login an inherit session uses, unless a slot owns it,
// then every signed-in slot in name order.
func autoAccounts(cfg *UserConfig, now time.Time) []autoAccount {
	slots := ConfiguredClaudeAccountSlots(cfg)
	inherited, _ := GetClaudeConfigDirSourceForInstance(&Instance{Tool: "claude"})
	feeds := ClaudeUsageFeedSlots(cfg)
	i := slices.IndexFunc(feeds, func(feed ClaudeAccountSlot) bool {
		return feed.ConfigDir == inherited && !slices.Contains(slots, feed)
	})
	var out []autoAccount
	if i >= 0 && claudeConfigDirHasPositiveLogin(inherited) {
		account := readAutoAccount(feeds[i], now)
		account.name = ""
		out = append(out, account)
	}
	for _, slot := range slots {
		if claudeConfigDirHasPositiveLogin(slot.ConfigDir) {
			out = append(out, readAutoAccount(slot, now))
		}
	}
	return out
}

func readAutoAccount(slot ClaudeAccountSlot, now time.Time) autoAccount {
	account := autoAccount{name: slot.Name}
	resets := map[quota.WindowKind]time.Time{}
	if store, err := quota.NewStore(slot.Name); err == nil {
		snapshots, _ := store.Load()
		for _, snapshot := range snapshots {
			if snapshot.ID != quota.ProviderClaude {
				continue
			}
			for _, w := range snapshot.Windows {
				if w.Kind != quota.WindowFiveHour && w.Kind != quota.WindowSevenDay {
					continue
				}
				account.known = true
				if w.ResetsAt != nil {
					resets[w.Kind] = time.Unix(*w.ResetsAt, 0)
				}
				if !w.Expired(now) {
					account.used = max(account.used, w.UsedPercentage)
				}
			}
		}
	}
	account.full = account.used >= 100 || accountRefused(slot.ConfigDir, resets, now)
	return account
}

// accountRefused reports whether the account's latest turn, in any session,
// was refused for usage and that refusal still holds. The reported figure is
// not enough: Claude has refused an account over its weekly limit while still
// reporting 43% used.
func accountRefused(dir string, resets map[quota.WindowKind]time.Time, now time.Time) bool {
	turn, at, ok := latestAccountTurn(dir, now)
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
func latestAccountTurn(dir string, now time.Time) (latest transcriptRecord, at time.Time, ok bool) {
	type transcript struct {
		path     string
		modified time.Time
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "projects", "*", "*.jsonl"))
	var files []transcript
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			files = append(files, transcript{path, info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b transcript) int { return b.modified.Compare(a.modified) })
	uuid := claudeAccountUUID(dir)
	for _, file := range files[:min(len(files), autoTurnFiles)] {
		if turn, when, found := lastTurnOfAccount(file.path, uuid, now); found && when.After(at) {
			latest, at, ok = turn, when, true
		}
	}
	return latest, at, ok
}

// lastTurnOfAccount reads the end of one transcript. Claude Code writes a
// session-owner row naming the account, and switch-account copies a
// conversation between accounts, so turns another account received are skipped.
// Turns without an owner row count.
func lastTurnOfAccount(path, uuid string, now time.Time) (last transcriptRecord, at time.Time, ok bool) {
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
		if !row.isAssistantTurn() || (owner != "" && uuid != "" && owner != uuid) {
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
		last, at, ok = row.transcriptRecord, when, true
	}
	return last, at, ok
}

// claudeAccountUUID returns the ID of the account signed in at dir, or "".
// Claude keeps the implicit ~/.claude's settings beside it, at ~/.claude.json.
func claudeAccountUUID(dir string) string {
	paths := []string{filepath.Join(dir, ".claude.json")}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(dir) == filepath.Join(home, ".claude") {
		paths = append(paths, filepath.Join(home, ".claude.json"))
	}
	for _, path := range paths {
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
