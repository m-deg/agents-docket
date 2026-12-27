package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every way of reading a pane has to give the usual prompt, because sending,
// status and the idle check all look for "›".
func TestCodexUsualPrompt_EveryCapture(t *testing.T) {
	frame, err := filepath.Abs(filepath.Join("..", "send", "testdata", "codex-0.180.0-ultra-lined.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in\n*capture-pane*) cat '" + frame + "' ;;\n" +
		"*list-clients*) printf '77\\tsome-session\\n' ;;\n*display-message*) echo %1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(binDir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	raw, err := os.ReadFile(frame)
	if err != nil {
		t.Fatal(err)
	}
	batched := NewSession("ultra-batched", t.TempDir())
	batched.primeCapture(string(raw), time.Now())
	pinned := &PinnedPane{s: NewSession("ultra-pinned", t.TempDir()), id: "%1"}
	s := func() *Session { return NewSession("ultra", t.TempDir()) }
	for name, capture := range map[string]func() (string, error){
		"CapturePane":               s().CapturePane,
		"a batched capture":         batched.CapturePane,
		"CapturePaneFresh":          s().CapturePaneFresh,
		"CapturePrimaryPaneFresh":   s().CapturePrimaryPaneFresh,
		"a pinned pane":             pinned.CapturePaneFresh,
		"CaptureFullHistory":        s().CaptureFullHistory,
		"CapturePrimaryFullHistory": s().CapturePrimaryFullHistory,
		"CaptureClientPane":         func() (string, error) { return s().CaptureClientPane(context.Background(), 77) },
	} {
		content, err := capture()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if plain := StripANSI(content); strings.Contains(plain, "»") || !strings.Contains(plain, "\n› Ask Codex to do anything") {
			t.Errorf("%s does not show the usual prompt", name)
		}
	}
}

// CapturePane reads through the control pipe while Agent Deck is open.
func TestCodexUsualPrompt_ThroughTheControlPipe(t *testing.T) {
	name := createTestSessionStrict(t, "ultra-prompt")
	frame, err := filepath.Abs(filepath.Join("..", "send", "testdata", "codex-0.180.0-ultra-lined.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"resize-window", "-t", name, "-x", "120", "-y", "60"},
		{"respawn-pane", "-k", "-t", name, "stty -echo; cat '" + frame + "'; exec sleep 60"},
	} {
		if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %s: %v: %s", args[0], err, out)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	original := GetPipeManager()
	pm := NewPipeManager(ctx, nil)
	SetPipeManager(pm)
	t.Cleanup(func() {
		SetPipeManager(original)
		pm.Close()
		cancel()
	})
	if err := pm.Connect(name, ""); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		piped, err := pm.CapturePane(name)
		if err == nil && strings.Contains(piped, "»") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pipe never showed the ultra prompt: %v", err)
		}
	}
	content, err := ReconnectSessionLazy(name, "ultra", "", "", "").CapturePane()
	if err != nil {
		t.Fatal(err)
	}
	if plain := StripANSI(content); strings.Contains(plain, "»") || !strings.Contains(plain, "\n› Ask Codex to do anything") {
		t.Errorf("the control pipe does not show the usual prompt:\n%s", plain)
	}
}
