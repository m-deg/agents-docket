package tmux

import (
	"strings"
	"testing"
)

// Claude's own answers can contain the words of a status line. "/effort status"
// alone made an idle session look busy until its answer had scrolled away.
func TestClaudeStatusWords_InTheConversation(t *testing.T) {
	for name, rows := range map[string][]string{
		"the answer to /effort status": {
			"❯ /effort status",
			"  ⎿  Current effort level: max (Maximum capability with deepest reasoning. May use excessive tokens",
			"     resulting in long response times or overthinking. Use sparingly for the hardest tasks.)",
			"",
		},
		"words on different rows": {
			"● Connecting the account failed. Extended thinking was off.",
			"  The reply used 340 tokens.",
			"",
		},
	} {
		frame := strings.Join(append(append([]string{}, rows...), inputBox(110)...), "\n")
		if !NewPromptDetector("claude").HasPrompt(frame) {
			t.Errorf("%s: the prompt is not seen", name)
		}
		if got := classifyCorpusSubstate("claude", frame); got != SubstateIdleAtEmptyPrompt {
			t.Errorf("%s: the state is %q, want %q", name, got, SubstateIdleAtEmptyPrompt)
		}
	}
}

func TestClaudeStatusWords_InAStatusLine(t *testing.T) {
	for _, status := range []string{
		"✻ Thinking… (25s · 340 tokens)",
		"· Connecting… (2s · 0 tokens)",
		"Thinking... (45s · 1234 tokens · esc to interrupt)",
	} {
		frame := strings.Join(append([]string{"❯ go on", "", status, ""}, inputBox(110)...), "\n")
		if NewPromptDetector("claude").HasPrompt(frame) {
			t.Errorf("%q does not count as busy", status)
		}
	}
}
