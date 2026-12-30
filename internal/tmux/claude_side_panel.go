package tmux

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// judgedPane is a captured pane as the status, idle and send checks read it.
func judgedPane(content string) string {
	return withoutClaudeSidePanel(codexUsualPrompt(content))
}

const panelLine = "│"

// narrowestConversation is a safe lower limit for the space that Claude leaves
// for the conversation, which is 55% of the width. A line further left belongs
// to a table.
const narrowestConversation = 40

// withoutClaudeSidePanel drops the panel that Claude 2.1.358 draws beside the
// conversation, such as its list of changed files. The panel says nothing about
// the session, but a file in it could make an idle session look busy, and any
// panel hid a turn that waits for background agents.
//
// The line between the two runs from the first row down to the input box, which
// is as wide as both. Codex's side conversation does not have this shape. It
// also runs beside the input box and can hold the keyboard, so those panes stay
// as they are.
func withoutClaudeSidePanel(content string) string {
	first, _, _ := strings.Cut(content, "\n")
	if !strings.Contains(first, panelLine) {
		return content
	}
	rows := strings.Split(content, "\n")
	for start := range first {
		if !strings.HasPrefix(first[start:], panelLine) {
			continue
		}
		column := ansi.StringWidthWc(first[:start])
		if column < narrowestConversation {
			continue
		}
		var ends []int
		for _, row := range rows {
			end := panelStart(row, column)
			if end < 0 {
				break
			}
			ends = append(ends, end)
		}
		beside, below := rows[:len(ends)], rows[len(ends):]
		if len(below) == 0 || !isRuleUnder(below[0], beside) {
			continue
		}
		for i, end := range ends {
			// tmux writes a colour only where it changes, so the next row needs
			// the ones that the panel sets.
			rows[i] = rows[i][:end] + ansi.Truncate(rows[i][end:], 0, "")
		}
		return strings.Join(rows, "\n")
	}
	return content
}

// emojiLeeway is by how many cells tmux and this code can disagree about the
// width of a row with an emoji.
const emojiLeeway = 2

// panelStart is where the line at column starts in row, or -1.
func panelStart(row string, column int) int {
	start, nearest := -1, emojiLeeway+1
	for at := range row {
		if !strings.HasPrefix(row[at:], panelLine) {
			continue
		}
		off := ansi.StringWidthWc(row[:at]) - column
		if off = max(off, -off); off < nearest {
			start, nearest = at, off
		}
	}
	return start
}

// isRuleUnder reports whether row is a line from the left edge that also runs
// under the panel and is at least as wide as the rows above it.
func isRuleUnder(row string, above []string) bool {
	width := ansi.StringWidthWc(row)
	return strings.HasPrefix(StripANSI(row), "─────") && !strings.Contains(row, panelLine) &&
		!slices.ContainsFunc(above, func(other string) bool { return ansi.StringWidthWc(other) > width+emojiLeeway })
}
