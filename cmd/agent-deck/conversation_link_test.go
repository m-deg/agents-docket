package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// A conversation that a session opens through its command is tracked, although
// the session records no conversation id.
func TestDiscoverSkipsConversationsInCommands(t *testing.T) {
	home := discoverHome(t)
	now := time.Now()
	proj := filepath.Join(home, "proj")
	writeCodex(t, home, proj, codexID1, "opened by a shell", "", now.Add(-time.Hour))
	writeClaude(t, home, proj, claudeID1, "opened by a wrapper", "", now.Add(-time.Hour))
	writeClaude(t, home, proj, claudeID2, "copied by a session", "", now.Add(-time.Hour))

	storage, err := session.NewStorageWithProfile("default")
	require.NoError(t, err)
	shell, wrapper, fork := session.NewInstance("shell", proj), session.NewInstance("wrapper", proj), session.NewInstance("fork", proj)
	shell.Command = "bash -lc 'codex resume " + codexID1 + "'"
	wrapper.Wrapper = "claude --resume " + claudeID1 + " {command}"
	fork.Command = "claude --resume " + claudeID2 + " --fork-session"
	instances := []*session.Instance{shell, wrapper, fork}
	require.NoError(t, storage.SaveWithGroups(instances, session.NewGroupTreeWithGroups(instances, nil)))
	require.NoError(t, storage.Close())

	rep := runDiscoverJSON(t, discoverOptions{Days: 14, Limit: 25}, now)
	require.Equal(t, []string{"claude:" + claudeID2}, recentIDs(rep))
}

func TestDiscoverMarksArchivedAndCountsTheRest(t *testing.T) {
	home := discoverHome(t)
	now := time.Now()
	proj := filepath.Join(home, "proj")
	archived := filepath.Join(home, ".codex", "archived_sessions", "rollout-2026-12-08T09-00-00-"+codexID1+".jsonl")
	writeFileAt(t, archived, codexRollout(t, codexID1, proj, "archived work", ""), now.Add(-time.Hour))
	writeClaude(t, home, proj, claudeID1, "second", "", now.Add(-2*time.Hour))
	writeClaude(t, home, proj, claudeID2, "third", "", now.Add(-3*time.Hour))

	rep := runDiscoverJSON(t, discoverOptions{Days: 14, Limit: 2}, now)
	require.Equal(t, []string{"codex:" + codexID1, "claude:" + claudeID1}, recentIDs(rep))
	require.Equal(t, 1, rep.More)
	require.True(t, rep.Recent[0].Archived)
	require.Equal(t, "cd -- "+proj+" && codex unarchive "+codexID1+" && codex resume "+codexID1, rep.Recent[0].ResumeHint)
	require.Equal(t, "codex unarchive "+codexID1+" && agent-deck add -c 'codex resume "+codexID1+"' "+proj, rep.Recent[0].AddHint)
	require.False(t, rep.Recent[1].Archived)
	require.Equal(t, "agent-deck add -c claude --resume-session "+claudeID1+" "+proj, rep.Recent[1].AddHint)

	require.Zero(t, runDiscoverJSON(t, discoverOptions{Days: 14, Limit: 25}, now).More)
}

func TestRemoteDiscoverIsReadOnly(t *testing.T) {
	for _, args := range [][]string{{"discover"}, {"discover", "--json", "--days", "30", "--limit", "50"}} {
		got, err := remoteCommandArgs(args)
		require.NoError(t, err, "%v", args)
		require.Equal(t, args, got)
	}
	for _, args := range [][]string{{"discover", "--limit", "100000"}, {"discover", "extra"}} {
		_, err := remoteCommandArgs(args)
		require.Error(t, err, "%v", args)
	}
}

// Conversations added without starting them stay idle when another command reads
// them, are not counted as lost, and cannot be added twice. Runs the real binary
// against a sandboxed HOME.
func TestAddedConversationsStayIdleAndSingle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess integration test in short mode")
	}
	binPath := agentDeckBinaryAs(t, "agent-deck-conversation-link")
	home := t.TempDir()
	env := sandboxedCLIEnv(home)
	run := func(args ...string) (string, error) {
		cmd := exec.Command(binPath, args...)
		cmd.Dir, cmd.Env = home, env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	refused := func(holder, action string, args ...string) {
		t.Helper()
		out, err := run(args...)
		require.Error(t, err, out)
		require.Contains(t, out, holder)
		require.Contains(t, out, action)
	}

	for _, args := range [][]string{
		{"add", t.TempDir(), "--no-parent", "-t", "claude-import", "-c", "claude", "--resume-session", claudeID1},
		{"add", t.TempDir(), "--no-parent", "-t", "codex-import", "-c", "codex resume " + codexID1},
		{"add", t.TempDir(), "--no-parent", "-t", "plain", "-c", "claude"},
	} {
		out, err := run(args...)
		require.NoError(t, err, out)
	}

	time.Sleep(2 * time.Second) // the time in which a new session never reads as an error
	for range 2 {
		out, err := run("list", "--json")
		require.NoError(t, err, out)
		var rows []struct{ Title, Status string }
		require.NoError(t, json.Unmarshal([]byte(out), &rows), out)
		require.Len(t, rows, 3)
		for _, row := range rows {
			require.Equal(t, "idle", row.Status, row.Title)
		}
	}
	out, err := run("fleet", "status", "--json")
	require.NoError(t, err, out)
	var fleet struct{ Down, Skipped int }
	require.NoError(t, json.Unmarshal([]byte(out), &fleet), out)
	require.Zero(t, fleet.Down)
	require.Equal(t, 3, fleet.Skipped)

	refused("claude-import", "session start", "add", t.TempDir(), "-t", "again", "-c", "claude", "--resume-session", claudeID1)
	refused("codex-import", "session start", "add", t.TempDir(), "-t", "again", "-c", "bash -lc 'codex resume "+codexID1+"'")
	folder := filepath.Join(home, "new-folder")
	refused("claude-import", "session start", "launch", folder, "--create-dir", "-t", "again", "-c", "claude", "--resume-session", claudeID1)
	require.NoDirExists(t, folder, "a refused launch leaves nothing behind")
	out, err = run("session", "archive", "codex-import")
	require.NoError(t, err, out)
	refused("codex-import", "session unarchive", "add", t.TempDir(), "-t", "again", "-c", "codex resume "+codexID1)

	out, err = run("add", t.TempDir(), "-t", "copy", "-c", "claude --resume "+claudeID1+" --fork-session")
	require.NoError(t, err, "a copy leaves the original alone: %s", out)

	out, err = run("-p", "new-profile", "launch", filepath.Join(home, "missing"), "-t", "first", "-c", "codex resume "+codexID1)
	require.Error(t, err, out)
	require.NotContains(t, out, "unknown profile", "a launch creates its profile")
}
