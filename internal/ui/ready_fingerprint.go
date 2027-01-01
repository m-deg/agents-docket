package ui

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// Check launch inputs before starting, after startup and at handoff.
// Use metadata, never contents, for account/config files.
func standbyFingerprint(i *session.Instance) string {
	program, err := exec.LookPath(i.Tool)
	if err != nil {
		return ""
	}
	deck, err := session.GetUserConfigPath()
	if err != nil {
		return ""
	}
	dir := i.StandbyConfigDir()
	if dir == "" {
		return ""
	}
	h := sha256.New()
	fmt.Fprintln(h, time.Now().Format("2006-01-02"), i.Account, dir)
	if i.Tool == "claude" {
		cfg, err := session.LoadUserConfig()
		if err != nil || cfg == nil {
			return ""
		}
		if cfg.Claude.DefaultAccount == "auto" {
			// A usage update or quota reset can change the chosen account between
			// periodic checks. Include scores, not report timestamps.
			now := time.Now()
			for _, slot := range session.ClaudeUsageFeedSlots(cfg) {
				fmt.Fprintln(h, slot.Name, slot.ConfigDir)
				for _, w := range session.ClaudeUsage(slot).Windows {
					fmt.Fprintln(h, w.Kind, w.UsedPercentage, w.Expired(now))
				}
			}
		}
	}
	valid := true
	add := func(path string) {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			valid = false
			return
		}
		fmt.Fprintf(h, "%q %d %d %v\n", path, info.Size(), info.ModTime().UnixNano(), info.Mode())
	}
	add(program)
	add(deck)
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", "AGENTS.override.md", "settings.json", "settings.local.json", "config.toml", "hooks.json", ".credentials.json", "auth.json"} {
		add(filepath.Join(dir, name))
	}
	for path := i.ProjectPath; ; path = filepath.Dir(path) {
		for _, name := range []string{"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", "AGENTS.override.md", ".mcp.json", ".claude/CLAUDE.md", ".claude/settings.json", ".claude/settings.local.json", ".codex/config.toml", ".codex/hooks.json", ".agent-deck/config.toml"} {
			add(filepath.Join(path, name))
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	for _, root := range []string{dir, filepath.Join(i.ProjectPath, ".claude"), filepath.Join(i.ProjectPath, ".agents"), filepath.Join(i.ProjectPath, ".codex")} {
		for _, glob := range []string{"skills/*/SKILL.md", "agents/*.md", "rules/*.md"} {
			paths, err := filepath.Glob(filepath.Join(root, glob))
			if err != nil {
				return ""
			}
			for _, path := range paths {
				add(path)
			}
		}
	}
	git := filepath.Join(i.ProjectPath, ".git")
	add(filepath.Join(git, "HEAD"))
	if data, err := os.ReadFile(filepath.Join(git, "HEAD")); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: "); ok && filepath.IsLocal(ref) {
			add(filepath.Join(git, ref))
		}
	}
	if !valid {
		return ""
	}
	return string(h.Sum(nil))
}
