package session

import (
	"os"
	"path/filepath"
	"time"
)

func (i *Instance) standby() bool { return i.tmuxSession != nil && i.tmuxSession.StandbyMarker != "" }

func (i *Instance) launchIdentityField(value string) string {
	if i.standby() {
		return "assigned on open; read agent-deck session current --json"
	}
	return identityField(value)
}

// AdoptStandby finishes the normal create path only once the dashboard
// has taken the pane out of the pool. Codex must not bind a conversation
// created in this directory by another session while this one waited.
func (i *Instance) AdoptStandby(title, group string, auto bool) {
	i.SetTitleThreadSafe(title)
	i.SetAutoName(auto)
	i.SetTitleLockedThreadSafe(!auto && i.GetTitleThreadSafe() != "")
	i.GroupPath = group
	i.CreatedAt = time.Now()
	i.SyncTmuxDisplayName()
	i.ensureIdentityFile()
	if i.Tool == "codex" {
		i.CodexStartedAt = i.CreatedAt.UnixMilli()
		i.startCodexDetection()
	}
}

func (i *Instance) DiscardStandby() {
	if !i.standby() {
		return
	}
	if i.tmuxSession.StandbyUntouched() {
		if err := i.KillAndWait(); err != nil {
			return
		}
	} else if exists, err := i.tmuxSession.ProbeExists(); err != nil || exists {
		i.tmuxSession.ExposeTouchedStandby()
		return
	}
	clearFreshStartToken(i.ID)
	if path, err := i.IdentityFilePath(); err == nil {
		_ = os.Remove(path)
		_ = os.Remove(filepath.Dir(path))
	}
}

func (i *Instance) StandbyConfigDir() string {
	if i.Tool == "codex" {
		return i.getCodexHomeDir()
	}
	return GetClaudeConfigDirForInstance(i)
}
