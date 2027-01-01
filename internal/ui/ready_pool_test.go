package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func TestReadyLaunchMatching(t *testing.T) {
	path := t.TempDir()
	options := []byte(`{"tool":"claude","options":{"model":"opus","session_mode":"new"}}`)
	k, ok := newReadyKey("", "claude", path, options, "")
	other, ok2 := newReadyKey("claude", "claude", path, []byte(`{"tool":"claude","options":{"model":"opus"}}`), "")
	if !ok || !ok2 || k != other {
		t.Fatal("dialog and quick launch should match")
	}
	if diff, _ := newReadyKey("claude", "claude", path, options, "sonnet"); diff == k {
		t.Fatal("ignored model")
	}
	for _, raw := range []string{`{"tool":"claude","options":{"session_mode":"continue"}}`, `{"tool":"claude","options":{"resume_session_id":"old"}}`, "bad"} {
		if _, ok := newReadyKey("claude", "claude", path, []byte(raw), ""); ok {
			t.Errorf("accepted %s", raw)
		}
	}
	if _, ok := newReadyKey("codex", "codex resume", path, nil, ""); ok {
		t.Fatal("accepted resume command")
	}
}

func TestReadySessionFreshness(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.Symlink("/bin/true", filepath.Join(dir, "codex")); err != nil {
		t.Fatal(err)
	}
	i := session.NewInstanceWithTool("waiting", dir, "codex")
	s := standby{inst: i, checked: time.Now(), fingerprint: standbyFingerprint(i)}
	if !s.fresh(time.Now()) || s.fresh(time.Now().Add(time.Hour)) {
		t.Fatal("unexpected readiness lifetime")
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.fresh(time.Now()) {
		t.Fatal("accepted stale instructions")
	}
}

func TestStandbyClaimOnce(t *testing.T) {
	home := setXDGTestHome(t)
	dir := t.TempDir()
	writeXDGTestConfig(t, home, "[ui]\nready_session_path = \""+dir+"\"\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.Symlink("/bin/true", filepath.Join(dir, "claude")); err != nil {
		t.Fatal(err)
	}
	inst := session.NewInstanceWithTool("ready", dir, "claude")
	tm := inst.GetTmuxSession()
	tm.MarkStandby("test")
	tm.RunCommandAsInitialProcess = true
	if err := tm.Start("printf 'Claude Code\\n─────────────────────────────────────────────────────\\n❯ \\n─────────────────────────────────────────────────────\\n'; sleep 60"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tm.Kill() })
	key := readyKey{tool: "claude", path: dir}
	s := &standby{key: key, inst: inst, fingerprint: standbyFingerprint(inst), checked: time.Now()}
	deadline := time.Now().Add(3 * time.Second)
	for !s.empty() {
		if time.Now().After(deadline) {
			t.Fatal("no empty prompt")
		}
		time.Sleep(20 * time.Millisecond)
	}
	p := &readyPool{slots: map[string]*standby{"claude": s}, dir: dir}
	if p.claim(key, "another", "wrong", "g", false) != nil {
		t.Fatal("claimed mismatched account")
	}
	start := time.Now()
	got := p.claim(key, "", "test title", "g", false)
	t.Logf("claim %v", time.Since(start))
	if got != inst || got.Title != "test title" || !got.TitleLocked || got.GroupPath != "g" || tm.StandbyMarker != "" {
		t.Fatal("failed to adopt session")
	}
	if p.claim(key, "", "again", "g", false) != nil {
		t.Fatal("claimed twice")
	}
	p.clear()
	if ok, err := tm.ProbeExists(); err != nil || !ok {
		t.Fatal("cleanup killed a claimed session")
	}
}

func TestReadySessionInvalidAccount(t *testing.T) {
	home := setXDGTestHome(t)
	writeXDGTestConfig(t, home, "[ui]\n")
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.Symlink("/bin/true", filepath.Join(dir, "claude")); err != nil {
		t.Fatal(err)
	}
	i := session.NewInstanceWithTool("waiting", dir, "claude")
	i.Account = "removed"
	s := standby{inst: i, checked: time.Now(), fingerprint: standbyFingerprint(i)}
	if s.fresh(time.Now()) {
		t.Fatal("worker would retain a standby with an invalid account")
	}
}
