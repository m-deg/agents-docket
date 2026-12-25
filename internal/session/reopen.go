package session

// CanReopenConversation reports whether starting the stopped session continues
// its saved conversation. CanRestartFresh only asks for a recorded ID, and a
// start whose transcript is missing opens an empty conversation. For tools
// other than Claude and Codex the answer is no, because a start can pick up the
// newest conversation of the project, which another session may be using.
//
// It only reads, so it is safe on a running session. canResumeClaudeSession is
// not: it can copy the transcript to another account.
func (i *Instance) CanReopenConversation() bool {
	switch {
	case IsClaudeCompatible(i.Tool):
		id := i.ClaudeSessionID
		return i.resumeIdentityAllowed(id).Allow && (!i.TranscriptIsResolvableLocally() ||
			sessionHasConversationData(i, id) || i.locateMovedClaudeConversation(id).Dir != "")
	case i.Tool == "codex" && i.Command != "" && i.Command != "codex":
		// buildCodexCommand runs a custom command as it is, without the ID.
		return false
	case IsCodexCompatible(i.Tool):
		// The same check as a start, which drops an ID without a rollout.
		return i.CodexSessionID != "" && codexRolloutExistsInHome(i.CodexSessionID, i.getCodexHomeDir())
	}
	return false
}
