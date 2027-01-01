package ui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/send"
	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/asheshgoplani/agent-deck/internal/statedb"
	"github.com/asheshgoplani/agent-deck/internal/tmux"
)

// Only plain, local, new conversations can share a launch. Never run a
// command copied from history or start agents in arbitrary past workspaces.
type readyKey struct{ tool, path, options string }

func newReadyKey(tool, command, path string, options json.RawMessage, model string) (readyKey, bool) {
	if tool == "" {
		tool, command = createSessionTool(command)
	}
	if (tool != "claude" && tool != "codex") || command != tool || !filepath.IsAbs(path) {
		return readyKey{}, false
	}
	if len(options) > 0 {
		var raw struct {
			Tool    string
			Options struct {
				Mode   string `json:"session_mode"`
				Resume string `json:"resume_session_id"`
			}
		}
		if json.Unmarshal(options, &raw) != nil || raw.Tool != tool || raw.Options.Resume != "" || (raw.Options.Mode != "" && raw.Options.Mode != "new") {
			return readyKey{}, false
		}
	}
	if model != "" {
		tmp := &session.Instance{Tool: tool, ToolOptionsJSON: options}
		if tmp.ApplyLaunchModel(model) != nil {
			return readyKey{}, false
		}
		options = tmp.ToolOptionsJSON
	}
	return readyKey{tool, path, string(session.StripResumeFields(options))}, true
}

type standby struct {
	key         readyKey
	inst        *session.Instance
	fingerprint string
	checked     time.Time
}
type readyPool struct {
	mu      sync.Mutex
	slots   map[string]*standby
	wake    chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc
	dir     string
	profile string
}

func (h *Home) startReadyPool(dir string) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	p := &readyPool{
		dir: dir, profile: h.profile, slots: make(map[string]*standby),
		wake: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel,
	}
	h.ready = p
	go p.run(ctx, h)
	p.notify()
}

// StopReadySessions is shared by normal shutdown, restart and signal exit.
func (h *Home) StopReadySessions() {
	if p := h.ready; p != nil {
		p.cancel()
		<-p.done
	}
}

func (p *readyPool) notify() {
	if p != nil {
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

func (p *readyPool) take(tool string) *standby {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.slots[tool]
	delete(p.slots, tool)
	return s
}

func (p *readyPool) put(s *standby) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slots[s.key.tool] = s
}

func (s *standby) discard() {
	if s == nil {
		return
	}
	s.inst.DiscardStandby()
}

func (s *standby) fresh(now time.Time) bool {
	return now.Sub(s.inst.CreatedAt) < time.Hour && now.Sub(s.checked) < time.Minute && s.fingerprint != "" &&
		s.inst.ValidateAccount() == nil && s.fingerprint == standbyFingerprint(s.inst)
}

func (s *standby) empty() bool {
	pane := s.inst.GetTmuxSession()
	raw, err := pane.CapturePaneFresh()
	return err == nil && send.EmptyAgentPrompt(s.key.tool, raw)
}

func (p *readyPool) claim(key readyKey, account, title, group string, auto bool) *session.Instance {
	if p == nil || p.dir != key.path {
		return nil
	}
	cfg, err := session.LoadUserConfig()
	if err != nil || cfg == nil || cfg.UI.ReadySessionPath != p.dir || len(cfg.Groups) > 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.slots[key.tool]
	if s == nil || s.key != key || account != "" && account != s.inst.Account {
		return nil
	}
	if !s.fresh(time.Now()) || !s.empty() || s.inst.GetTmuxSession().ClaimStandby() != nil {
		p.notify()
		return nil
	}
	delete(p.slots, key.tool)
	p.notify()
	s.inst.AdoptStandby(title, group, auto)
	return s.inst
}

func (p *readyPool) targets(h *Home) map[string]readyKey {
	result := map[string]readyKey{}
	latest := map[string]time.Time{}
	h.instancesMu.RLock()
	defer h.instancesMu.RUnlock()
	for _, i := range h.instances {
		if i.IsArchived() || i.IsSubSession() || i.IsWorktree() || i.IsMultiRepo() || i.IsSandboxed() || i.IsSSH() {
			continue
		}
		f := i.DisplayFieldsThreadSafe()
		if f.ProjectPath != p.dir || !i.CreatedAt.After(latest[f.Tool]) || f.Wrapper != "" || len(f.ExtraArgs) > 0 {
			continue
		}
		cmd := f.Command
		if cmd == "" {
			cmd = f.Tool
		}
		key, ok := newReadyKey(f.Tool, cmd, f.ProjectPath, session.StripResumeFields(f.ToolOptionsJSON), "")
		if ok {
			latest[f.Tool] = i.CreatedAt
			result[f.Tool] = key
		}
	}
	return result
}

func (p *readyPool) clear() {
	for _, tool := range []string{"claude", "codex"} {
		p.take(tool).discard()
	}
}

func (p *readyPool) run(ctx context.Context, h *Home) {
	defer close(p.done)
	defer p.clear()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	retry := map[string]time.Time{}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-p.wake:
		}
		cfg, err := session.LoadUserConfig()
		if err != nil || cfg == nil || cfg.UI.ReadySessionPath != p.dir || len(cfg.Groups) > 0 || !waitTimerPrimary() {
			p.clear()
			continue
		}
		targets := p.targets(h)
		for _, tool := range []string{"codex", "claude"} {
			if ctx.Err() != nil {
				return
			}
			key, ok := targets[tool]
			s := p.take(tool)
			if !ok || session.GetToolCommand(tool) != tool {
				s.discard()
				continue
			}
			now := time.Now()
			if s != nil && s.key == key && s.fresh(now) && s.empty() && s.inst.GetTmuxSession().StandbyUntouched() {
				p.put(s)
				continue
			}
			if now.Before(retry[tool]) {
				s.discard()
				continue
			}
			account, err := resolveCreateAccount("", tool, tool, false, session.GroupPathForProject(p.dir), nil)
			if err == nil && s != nil && s.key == key && s.inst.Account == account {
				s.checked = now
				if s.fresh(now) && s.empty() && s.inst.GetTmuxSession().StandbyUntouched() {
					p.put(s)
					continue
				}
			}
			s.discard()
			retry[tool] = now.Add(time.Minute)
			if err != nil || ctx.Err() != nil {
				continue
			}
			inst := session.NewInstanceWithTool("standby-"+tool, p.dir, tool)
			inst.Command = tool
			if key.options != "" {
				inst.ToolOptionsJSON = json.RawMessage(key.options)
			}
			if account != "" {
				inst.Account = account
			}
			s = &standby{key: key, inst: inst, checked: now, fingerprint: standbyFingerprint(inst)}
			if s.fingerprint == "" {
				continue
			}
			inst.GetTmuxSession().MarkStandby(p.profile)
			if err := inst.Start(); err != nil || inst.SpawnWarning() != "" || !s.wait(ctx) {
				s.discard()
				continue
			}
			delete(retry, tool)
			p.put(s)
		}
	}
}

func (s *standby) wait(ctx context.Context) bool {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	confirmed := 0
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timeout.C:
			return false
		case <-ticker.C:
			if !s.empty() {
				confirmed = 0
				continue
			}
			confirmed++
			if confirmed >= 3 {
				return s.fresh(time.Now()) && s.inst.GetTmuxSession().StandbyUntouched()
			}
		}
	}
}

// Reap on the status worker even if prestarting was disabled after a crash.
// Retry later if the database is unavailable or an owner PID was reused.
func reapAbandonedSessions(profile string) {
	if db := statedb.GetGlobal(); db != nil {
		tmux.ReapStandby(profile, func(id string) bool {
			row, err := db.LoadInstanceByID(id)
			return err == nil && row == nil
		})
	}
}
