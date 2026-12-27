package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Codex 0.180 draws a bold "»" in the composer at ultra effort. Real captures
// with and without a known background colour must get the usual "›".
func TestCodexUsualPrompt_RealUltraCaptures(t *testing.T) {
	for _, look := range []string{"lined", "shaded"} {
		data, err := os.ReadFile(filepath.Join("..", "send", "testdata", "codex-0.180.0-ultra-"+look+".ansi"))
		if err != nil {
			t.Fatal(err)
		}
		raw := string(data)
		got := codexUsualPrompt(raw)
		if want := strings.Replace(raw, "»", "›", 1); got != want || got == raw {
			t.Errorf("%s: the composer did not get its usual prompt", look)
		}
	}
}

// Anything else that starts with "»" is not Codex's composer: reading a shell
// as one would let a message be typed into it.
func TestCodexUsualPrompt_LeavesOtherRowsAlone(t *testing.T) {
	line := "────────────────────"
	for name, content := range map[string]string{
		"a shell prompt":           "$ ls\nfile\n\x1b[1m\x1b[35m»\x1b[0m ",
		"a shell under a line":     line + "\n\x1b[1m»\x1b[0m ls\nfile",
		"lines of different width": line + "\n» hi\n" + line + "──\n  foot",
		"a quote above the input":  line + "\n» quoted\n" + line + "\n" + line + "\n› hi\n" + line + "\n  foot",
		"the usual prompt":         line + "\n› say »hi«\n" + line + "\n  foot",
		"a shaded row of text":     "\x1b[48;2;44;44;44mtext\n»\x1b[48;2;44;44;44m hi\n  foot",
		"a shell under a shade":    "\x1b[48;5;17m\n\x1b[0m» \n  foot",
		"a shell in a shade":       "\x1b[48;5;17m\n» \x1b[48;5;17mls",
		"a colour with a 48 in it": "\x1b[38;2;48;100;120m\n»\x1b[38;2;48;100;120m hi\n  foot",
		"a quote above a shell":    line + "\n» quoted\n" + line + "\n$ ",
		"a box without a footer":   line + "\n» hi\n" + line + "\n",
		"the first row":            "» hi\n" + line,
	} {
		if got := codexUsualPrompt(content); got != content {
			t.Errorf("%s:\n%q\nbecame\n%q", name, content, got)
		}
	}
}

func TestCodexUsualPrompt_KeepsTheRestOfTheRow(t *testing.T) {
	line := "────────────────────"
	in := line + "\n\x1b[1m\x1b[38;2;186;130;255m»\x1b[0m say »hi«\n  more\n" + line + "\n  foot"
	want := line + "\n\x1b[1m\x1b[38;2;186;130;255m›\x1b[0m say »hi«\n  more\n" + line + "\n  foot"
	if got := codexUsualPrompt(in); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}
