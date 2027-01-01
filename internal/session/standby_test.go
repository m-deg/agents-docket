package session

import (
	"os"
	"testing"
	"time"
)

func TestStandbyCodexIgnoresRolloutsWhileWaiting(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	i := NewInstanceWithTool("waiting", project, "codex")
	i.CodexStartedAt = time.Now().Add(-time.Hour).UnixMilli()
	before := time.Now().Add(-time.Minute)
	path := writeCodexSessionFile(t, home, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", project)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	i.AdoptStandby("claimed", "group", false)
	codexDetections.Wait()
	if i.CodexSessionID != "" || i.queryCodexSession(nil, true) != "" {
		t.Fatal("adopted another session's rollout")
	}
	const id = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	writeCodexSessionFile(t, home, id, project)
	if got := i.queryCodexSession(nil, true); got != id {
		t.Fatalf("first new rollout: got %q", got)
	}
}
