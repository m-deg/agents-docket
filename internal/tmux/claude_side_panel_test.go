package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	panelColumn = 60
	panelWidth  = 100
)

// besidePanel draws a pane as Claude 2.1.358 does with /diff open: the end of
// the conversation, a line, the panel, and the input box below both.
func besidePanel(conversation, panel []string) string {
	rows := make([]string, 0, len(panel)+6)
	for i, shown := range panel {
		text := ""
		if at := i - (len(panel) - len(conversation)); at >= 0 {
			text = conversation[at]
		}
		rows = append(rows, text+strings.Repeat(" ", panelColumn-ansi.StringWidthWc(text))+"│"+shown)
	}
	return strings.Join(append(rows, inputBox(panelWidth)...), "\n")
}

func inputBox(width int) []string {
	rule := strings.Repeat("─", width)
	return []string{rule, "❯ ", rule, "", "  ⏵⏵ bypass permissions on (shift+tab to cycle)", ""}
}

// diffPanel mentions everything that a check could take for a sign of life.
var diffPanel = []string{
	"",
	"2 files changed +16 -5   /diff to close",
	"docs/states.md                 +12 -3",
	"testdata/spinner.txt             +4 -2",
	"──────────────────────────────────────",
	" 11  ## Thinking about connecting…",
	" 12 +✳ Gusting… (35s · ↑ 673 tokens)",
	" 13 +Press esc to interrupt",
	" 14 +⠋ Loading",
	" 15 +❯ 1. Yes, allow once",
	" 16 +Enter to select · Esc to cancel",
	" 17  │ Unit 1 │ Thinking │",
	" 18 -Please run /login · API Error: 401",
	"",
}

func TestClaudeSidePanel_DoesNotChangeTheState(t *testing.T) {
	for name, tc := range map[string]struct {
		conversation []string
		want         Substate
	}{
		"an idle session that shows its usage": {
			[]string{"❯ /usage", "  ⎿  Current session: 21% used", "       26%  Trim AGENTS.md · 30k tokens per request", ""},
			SubstateIdleAtEmptyPrompt,
		},
		"an idle session with a full context": {
			[]string{"● Done.", "", "✻ Baked for 19s · done 9:36 AM", "           new task? /clear to save 312.5k tokens"},
			SubstateIdleAtEmptyPrompt,
		},
		"a turn that has just started": {
			[]string{"❯ go on", "", "· Quantumizing…", ""},
			SubstateRunning,
		},
		"a turn that waits for its agents": {
			[]string{"● Agents started.", "", "✻ Waiting for 2 background agents to finish", ""},
			SubstateBackgroundWork,
		},
	} {
		t.Run(name, func(t *testing.T) {
			alone := strings.Join(append(append([]string{}, tc.conversation...), inputBox(panelWidth)...), "\n")
			if got := classifyCorpusSubstate("claude", alone); got != tc.want {
				t.Fatalf("without a panel the state is %q, want %q", got, tc.want)
			}
			for panel, shown := range map[string][]string{"the diff": diffPanel, "a blank": make([]string, 12)} {
				if got := classifyCorpusSubstate("claude", judgedPane(besidePanel(tc.conversation, shown))); got != tc.want {
					t.Errorf("beside %s panel the state is %q, want %q", panel, got, tc.want)
				}
			}
		})
	}
}

func TestClaudeSidePanel_CutsOnlyThePanel(t *testing.T) {
	long := strings.Repeat("a", narrowestConversation)
	for name, conversation := range map[string][]string{
		"text": {"● Done.", "", "  \x1b[31mred│\x1b[0m", ""},
		"a table with emoji and wide characters": {
			"  │ Page   │ State      │", "  │ ✅ APs │ ⚠️ Missing │", "  │ 日本   │ Live       │", "",
		},
		"a table and a line from the first row on": {
			"│ " + long + " │ 12 │", "│ " + long + " │ 14 │", strings.Repeat("─", panelColumn), "",
		},
		"a bar right beside the panel": {"", strings.Repeat("a", panelColumn-2) + "│b", strings.Repeat("a", panelColumn-1) + "│", ""},
	} {
		raw := besidePanel(conversation, []string{"", "+added │ row │", "Press esc to interrupt", ""})
		// tmux and this code can disagree about the width of an emoji.
		raw = strings.Replace(raw, "⚠️ Missing │ ", "⚠️ Missing │", 1)
		rows := strings.Split(judgedPane(raw), "\n")
		for i, want := range conversation {
			if got := strings.TrimRight(StripANSI(rows[i]), " "); got != StripANSI(want) {
				t.Errorf("%s: row %d is %q, want %q", name, i, got, StripANSI(want))
			}
		}
		if got, want := strings.Join(rows[len(conversation):], "\n"), strings.Join(inputBox(panelWidth), "\n"); got != want {
			t.Errorf("%s: the input box became\n%s", name, got)
		}
	}
}

// tmux writes a colour only where it changes, so one that the panel turns on or
// off counts for the next row too.
func TestClaudeSidePanel_KeepsItsColours(t *testing.T) {
	rows := strings.Split(judgedPane(besidePanel(nil, []string{"\x1b[1mfiles\x1b[0m", "\x1b[42m +added", "\x1b[49m"})), "\n")
	for i, want := range []string{"\x1b[1m\x1b[0m", "\x1b[42m", "\x1b[49m"} {
		if got := strings.TrimLeft(rows[i], " "); got != want {
			t.Errorf("row %d keeps %q, want %q", i, got, want)
		}
	}
}

func TestClaudeSidePanel_LeavesOtherPanesAlone(t *testing.T) {
	table := []string{"  │ Unit │ Questions │", "  │ 1    │ 12        │", "  │ 2    │ 14        │"}
	codex := func(row string) string { return row + strings.Repeat(" ", panelColumn-ansi.StringWidthWc(row)) + "│" }
	rule := strings.Repeat("─", panelColumn)
	for name, rows := range map[string][]string{
		"no panel":                 append([]string{"● Done.", ""}, inputBox(panelWidth)...),
		"a table":                  append(append(append([]string{}, table...), ""), inputBox(panelWidth)...),
		"a table right above":      append(append([]string{"● The table:"}, table...), inputBox(panelWidth)...),
		"a table that fills it":    append(append([]string{}, table...), inputBox(panelWidth)...),
		"a narrow line underneath": append(append([]string{}, table...), "──────────", "text"),
		"an indented line":         append(append([]string{}, table...), "  "+strings.Repeat("─", panelWidth), "text"),
		"a table to the end":       table,
		// Codex's side conversation runs down beside its input box and has one
		// of its own, so which of them gets the keys is unknown.
		"Codex with a side conversation": {
			codex("• Done.") + "› can you explain it?", codex("") + "• Yes.", codex(rule),
			codex("› Ask Codex to do anything") + "›", codex(rule), codex("  gpt · high") + "  gpt · high", "",
		},
		"nothing": {""},
	} {
		if content := strings.Join(rows, "\n"); judgedPane(content) != content {
			t.Errorf("%s:\n%s\nbecame\n%s", name, content, judgedPane(content))
		}
	}
}

// Status, sending and the idle check each read a pane in their own way. Only
// the copy that a person asks for keeps the panel.
func TestClaudeSidePanel_EveryCapture(t *testing.T) {
	raw := besidePanel([]string{"● Done.", ""}, diffPanel)
	dir := t.TempDir()
	frame := filepath.Join(dir, "frame")
	if err := os.WriteFile(frame, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$*\" in\n*capture-pane*) cat '" + frame + "' ;;\n*display-message*) echo %1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	batched := NewSession("panel-batched", t.TempDir())
	batched.primeCapture(raw, time.Now())
	pinned := &PinnedPane{s: NewSession("panel-pinned", t.TempDir()), id: "%1"}
	s := func() *Session { return NewSession("panel", t.TempDir()) }
	for name, tc := range map[string]struct {
		capture func() (string, error)
		panel   bool
	}{
		"CapturePane":             {s().CapturePane, false},
		"a batched capture":       {batched.CapturePane, false},
		"CapturePaneFresh":        {s().CapturePaneFresh, false},
		"CapturePrimaryPaneFresh": {s().CapturePrimaryPaneFresh, false},
		"a pinned pane":           {pinned.CapturePaneFresh, false},
		"CaptureShownPane":        {s().CaptureShownPane, true},
		"CaptureFullHistory":      {s().CaptureFullHistory, true},
	} {
		content, err := tc.capture()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(content, "/diff to close") != tc.panel || !strings.Contains(content, "● Done.") {
			t.Errorf("%s: want the panel %v, got\n%s", name, tc.panel, content)
		}
	}
}
