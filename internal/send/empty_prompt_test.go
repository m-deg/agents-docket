package send

import "testing"

func TestEmptyAgentPrompt(t *testing.T) {
	for _, tc := range []struct {
		tool, raw string
		want      bool
	}{
		{"claude", readyPane(nil, ""), true},
		{"claude", readyPane(nil, "draft"), false},
		{"codex", issue2536Frame("› Ask Codex to do anything", "", "  gpt-5 · /tmp"), true},
		{"codex", issue2536Frame("› some draft", "", "  gpt-5 · /tmp"), false},
		{"codex", "› 1. Trust folder\n  2. Exit", false},
		{"codex", "loading", false},
	} {
		if EmptyAgentPrompt(tc.tool, tc.raw) != tc.want {
			t.Errorf("unexpected readiness for %q", tc.raw)
		}
	}
}
