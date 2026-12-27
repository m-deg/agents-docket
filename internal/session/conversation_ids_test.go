package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversationHolder(t *testing.T) {
	const id, other = "0a1b2c3d-1111-4222-8333-444455556666", "0a1b2c3d-1111-4222-8333-444455557777"
	for name, inst := range map[string]*Instance{
		"recorded by Claude": {Tool: "claude", ClaudeSessionID: id},
		"recorded by Codex":  {Tool: "codex", CodexSessionID: id},
		"Codex command":      {Tool: "codex", Command: "codex resume " + id},
		"shell command":      {Tool: "shell", Command: "bash -lc 'cd /work && codex resume " + id + "; exec bash'"},
		"wrapper":            {Tool: "shell", Command: "bash", Wrapper: "claude --resume=" + id + " {command}"},
		"extra arguments":    {Tool: "claude", Command: "claude", ExtraArgs: []string{"--resume", id}},
	} {
		assert.Same(t, inst, ConversationHolder([]*Instance{nil, {Tool: "shell"}, inst}, []string{id}), name)
		assert.Nil(t, ConversationHolder([]*Instance{inst}, []string{other}), name)
		assert.Nil(t, ConversationHolder([]*Instance{inst}, nil), name)
	}
	assert.Equal(t, []string{"ses_4f2aB"}, CommandConversationIDs("opencode --session ses_4f2aB"))
	assert.Equal(t, []string{"20260814_101329_7730e5"}, CommandConversationIDs("hermes --resume 20260814_101329_7730e5"))
	assert.Equal(t, []string{"ses_4f2aB"}, CommandConversationIDs("opencode -s ses_4f2aB"))
	assert.Equal(t, []string{id}, CommandConversationIDs("codex resume --yolo "+id))
	assert.Equal(t, []string{id, other}, CommandConversationIDs("codex resume "+id+"; codex resume "+other, "claude --resume X --fork-session"))
	for _, command := range []string{
		"codex", "claude --model opus",
		"claude --resume " + id + " --fork-session", // a copy leaves the original free
		WithExtraArgs("claude --resume "+id, []string{"--fork-session"}),
		"codex resume --last; deploy --project " + id,
		"deploy --project " + id,
		"bash /tmp/" + id + "/resume.sh",
	} {
		assert.Empty(t, CommandConversationIDs(command), command)
	}
}

func TestCheckConversationFree(t *testing.T) {
	const id = "0a1b2c3d-1111-4222-8333-444455556666"
	holder := &Instance{ID: "holder-id", Title: "holder", Tool: "codex", Command: "codex resume " + id}
	instances := []*Instance{holder}

	assert.NoError(t, CheckConversationFree(instances, "", "codex"))
	assert.NoError(t, CheckConversationFree(instances, "", "codex fork "+id))
	for _, err := range []error{
		CheckConversationFree(instances, id),
		CheckConversationFree(instances, "", "claude", "bash -lc 'codex resume "+id+"'"),
	} {
		assert.ErrorContains(t, err, `"holder"`)
		assert.ErrorContains(t, err, "agent-deck session start holder-id")
	}
	holder.ArchivedAt = time.Now()
	assert.ErrorContains(t, CheckConversationFree(instances, id), "agent-deck session unarchive holder-id")
}

// With default_account = "auto" a new session may start on any account, but a
// resumed one must start where its conversation is.
func TestClaudeAccountWithConversation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	config := filepath.Join(home, ".config", "agent-deck", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(config), 0o700))
	require.NoError(t, os.WriteFile(config, []byte("[claude]\ndefault_account = \"auto\"\n\n"+
		"[profiles.one.claude]\nconfig_dir = \"~/.claude-one\"\n\n[profiles.two.claude]\nconfig_dir = \"~/.claude-two\"\n\n"+
		"[groups.work.claude]\nconfig_dir = \"~/.claude-work\"\n"), 0o600))
	ClearUserConfigCache()
	t.Cleanup(ClearUserConfigCache)
	project := filepath.Join(home, "project")
	write := func(configDir, id string, age time.Duration) {
		path := filepath.Join(home, configDir, "projects", ConvertToClaudeDirName(project), id+".jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
		at := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(path, at, at))
	}
	const inTwo, inherited, copied, missing = "0a1b2c3d-1111-4222-8333-000000000001", "0a1b2c3d-1111-4222-8333-000000000002",
		"0a1b2c3d-1111-4222-8333-000000000003", "0a1b2c3d-1111-4222-8333-000000000004"
	const grouped = "0a1b2c3d-1111-4222-8333-000000000005"
	write(".claude-one", grouped, time.Hour)
	write(".claude-work", grouped, time.Minute)
	write(".claude-two", inTwo, 0)
	write(".claude", inherited, 0)
	write(".claude", copied, time.Hour)
	write(".claude-one", copied, time.Minute)

	for id, want := range map[string]string{inTwo: "two", inherited: "", copied: "one"} {
		account, found := ClaudeAccountWithConversation(&Instance{Tool: "claude", ProjectPath: project}, id)
		assert.True(t, found, id)
		assert.Equal(t, want, account, id)
	}
	_, found := ClaudeAccountWithConversation(&Instance{Tool: "claude", ProjectPath: project}, missing)
	assert.False(t, found)

	// The newest copy is in the login of the session's group.
	account, found := ClaudeAccountWithConversation(&Instance{Tool: "claude", ProjectPath: project, GroupPath: "work"}, grouped)
	assert.True(t, found)
	assert.Empty(t, account, "an account would override the group's login")
}
