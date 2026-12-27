package tmux

import (
	"regexp"
	"strings"
)

// CodexPlainComposer blanks the two lines Codex draws above and below its
// composer when the terminal did not tell it the background colour (0.177.1),
// which is always so in a session nobody is attached to:
//
//	────────────────────────────
//	› Ask Codex to do anything
//	────────────────────────────
//	  model · ~/work
//
// With a known colour Codex shades the same rows and leaves both blank, so
// what reads the composer sees one layout. Rows keep their places and other
// rows their ANSI attributes. Only a pair counts: full lines of the same width
// from column 0, right above the last "›" row and right below its input rows.
func CodexPlainComposer(content string) string {
	rows := strings.Split(content, "\n")
	for i := len(rows) - 1; i > 0; i-- {
		if strings.HasPrefix(StripANSI(rows[i]), codexPromptGlyph) {
			if end := codexLinedEnd(rows, i); end > 0 {
				rows[i-1], rows[end] = "", ""
				return strings.Join(rows, "\n")
			}
			break
		}
	}
	return content
}

// codexLinedEnd is the row of the line under a composer whose input starts at
// row prompt right under a line of the same width, else 0.
func codexLinedEnd(rows []string, prompt int) int {
	width := codexComposerLine(rows[prompt-1])
	if width == 0 {
		return 0
	}
	for i := prompt + 1; i < len(rows); i++ {
		if codexComposerLine(rows[i]) == width {
			return i
		}
		// Input rows are indented by two columns; a blank one is part of the text.
		if row := StripANSI(rows[i]); strings.TrimSpace(row) != "" && !strings.HasPrefix(row, "  ") {
			return 0
		}
	}
	return 0
}

// codexUltraGlyph is what Codex 0.180 draws at ultra effort in place of the
// composer's "›". Sent messages in the transcript keep "›".
const codexUltraGlyph = "»"

// codexShade is the background tmux reports for Codex's box, when Codex knows
// the terminal's colours. tmux writes it as a sequence of its own.
var codexShade = regexp.MustCompile(`\x1b\[48;[0-9;:]+m`)

// codexUsualPrompt gives the composer its usual "›", so that everything that
// reads a captured pane finds it at every effort level. A shell can have a "»"
// prompt too, and reading one as a composer would let a message be typed into
// it, so the row has to be in Codex's box with nothing but its footer below.
func codexUsualPrompt(content string) string {
	if !strings.Contains(content, codexUltraGlyph) {
		return content
	}
	rows := strings.Split(content, "\n")
	for i := len(rows) - 1; i > 0; i-- {
		row := StripANSI(rows[i])
		if strings.HasPrefix(row, codexPromptGlyph) {
			break
		}
		if !strings.HasPrefix(row, codexUltraGlyph) {
			continue
		}
		end := codexLinedEnd(rows, i)
		if end == 0 && codexShadedPrompt(rows[i-1], rows[i]) {
			end = i
		}
		if end > 0 && codexFooterOnly(rows[end+1:]) {
			rows[i] = strings.Replace(rows[i], codexUltraGlyph, codexPromptGlyph, 1)
			return strings.Join(rows, "\n")
		}
		break
	}
	return content
}

// codexShadedPrompt reports whether prompt and the blank row above it have the
// same shade.
func codexShadedPrompt(above, prompt string) bool {
	shade := codexShade.FindString(above)
	return shade != "" && strings.TrimSpace(StripANSI(above)) == "" && strings.Contains(prompt, shade)
}

// codexFooterOnly reports whether rows hold text, all of it indented by two
// columns as Codex draws the rest of the input and the footer.
func codexFooterOnly(rows []string) bool {
	found := false
	for _, row := range rows {
		row = StripANSI(row)
		if strings.TrimSpace(row) == "" {
			continue
		}
		if !strings.HasPrefix(row, "  ") {
			return false
		}
		found = true
	}
	return found
}

// codexComposerLine is the width of a row that is nothing but a line, else 0.
func codexComposerLine(row string) int {
	row = strings.TrimRight(StripANSI(row), " \r")
	n := strings.Count(row, "─")
	if n < 4 || strings.Trim(row, "─") != "" {
		return 0
	}
	return n
}
