package session

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	// commandConversationID is the id in a command such as `codex resume <id>`:
	// a UUID, or the form of OpenCode or Hermes. Other UUIDs in a command are not
	// conversations.
	commandConversationID = regexp.MustCompile(`(?:\bresume\b|--session(?:-id)?\b|--conversation\b|(?:^|\s)-[rs]\b).*?` +
		`[\s='"]([0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}|ses_[0-9A-Za-z]+|[0-9]{8}_[0-9]{6}_[0-9a-f]+)\b`)
	commandSeparator = regexp.MustCompile(`[;&|\n]`)
	// commandForks matches a command that copies a conversation instead of
	// continuing it.
	commandForks = regexp.MustCompile(`(?:^|\s)--fork(?:-session)?\b`)
)

// CommandConversationIDs returns the conversations a session's command and
// wrapper open. A session added as `codex resume <id>`, or as a shell that runs
// it, records no conversation id of its own.
func CommandConversationIDs(commands ...string) []string {
	var ids []string
	for _, command := range commandSeparator.Split(strings.Join(commands, "\n"), -1) {
		if match := commandConversationID.FindStringSubmatch(command); match != nil && !commandForks.MatchString(command) {
			ids = append(ids, match[1])
		}
	}
	return ids
}

// WithExtraArgs is the command as it runs with the session's extra arguments.
func WithExtraArgs(command string, extraArgs []string) string {
	return strings.Join(append([]string{command}, extraArgs...), " ")
}

// ConversationIDs returns every native conversation the session holds.
func (i *Instance) ConversationIDs() []string {
	devinSessionID := i.devinBindingID()
	i.mu.RLock()
	defer i.mu.RUnlock()
	ids := CommandConversationIDs(WithExtraArgs(i.Command, i.ExtraArgs), i.Wrapper)
	for _, id := range []string{
		i.ClaudeSessionID, i.CodexSessionID, i.GeminiSessionID, i.OpenCodeSessionID, i.HermesSessionID, i.KimiSessionID,
		i.AntigravitySessionID, devinSessionID, i.PiSessionID, i.CopilotSessionID, i.GenericSessionID,
	} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ConversationHolder returns a session, archived or not, that already holds one
// of the conversations ids, or nil. The SSH host does not matter, because the
// save-time guard and the cleanup at a start keep an id on one session too.
func ConversationHolder(instances []*Instance, ids []string) *Instance {
	for _, inst := range instances {
		if inst != nil && slices.ContainsFunc(inst.ConversationIDs(), func(id string) bool { return slices.Contains(ids, id) }) {
			return inst
		}
	}
	return nil
}

// CheckConversationFree returns an error that names the session which already
// holds a conversation that a new session would open: resumeSessionID, or one in
// its commands. Two sessions on one conversation write to the same transcript.
func CheckConversationFree(instances []*Instance, resumeSessionID string, commands ...string) error {
	ids := CommandConversationIDs(commands...)
	if resumeSessionID != "" {
		ids = append(ids, resumeSessionID)
	}
	holder := ConversationHolder(instances, ids)
	if holder == nil {
		return nil
	}
	action := "start"
	if holder.IsArchived() {
		action = "unarchive"
	} else if holder.Exists() {
		action = "attach"
	}
	return fmt.Errorf("this conversation is already in session %q; open it with: agent-deck session %s %s",
		holder.Title, action, holder.ID)
}
