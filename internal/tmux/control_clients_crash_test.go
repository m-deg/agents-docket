package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tmux before 3.7 crashes, with every session on it, when a session starts or
// ends while a control client connects (tmux #4980). So nothing may start a
// control client there: neither a session's pipe nor the insert mode's sender.
// The running server decides, because the tmux program may be newer than it.
func TestNoControlClientsOnATmuxTheyCrash(t *testing.T) {
	previous := ControlClientsCrash
	ControlClientsCrash = controlClientsCrashServer
	t.Cleanup(func() { ControlClientsCrash = previous })

	for server, connects := range map[string]bool{
		"3.3a": false, "3.6b": false, "next-3.7": false, "": false, "3.7": true, "3.8a": true, "master": true,
	} {
		t.Run("server "+server, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			binary := filepath.Join(dir, "tmux")
			script := `#!/bin/sh
[ "$1" = -V ] && { echo 'tmux 3.8a'; exit; }
case "$*" in *display-message*version*) [ -n "` + server + `" ] || exit 1; echo '` + server + `'; exit;; esac
echo "$*" >> '` + calls + `'
case "$*" in *send-keys*) exit 0;; esac
exit 1
`
			require.NoError(t, os.WriteFile(binary, []byte(script), 0o755)) // #nosec G306 -- test helper must be executable
			socket := "crash-test-" + filepath.Base(dir) + strings.ReplaceAll(server, ".", "-")
			setSocketBinariesForTest(t, map[string]string{socket: binary})
			called := func() string {
				log, _ := os.ReadFile(calls) // #nosec G304 -- test file
				_ = os.Remove(calls)
				return string(log)
			}

			pm := NewPipeManager(t.Context(), nil)
			t.Cleanup(pm.Close)
			assert.Equal(t, connects, pm.Wants("s", socket))
			err := pm.Connect("s", socket)
			assert.Equal(t, connects, strings.Contains(called(), " -C "), "session pipe")
			if !connects {
				assert.NoError(t, err, "a session without a pipe is polled, not broken")
			}

			keys, err := OpenKeySender(socket, "s:2")
			if connects {
				require.Error(t, err, "the stand-in accepts no client")
				assert.Contains(t, called(), " -C ", "insert mode")
				return
			}
			require.NoError(t, err)
			require.NoError(t, keys.SendKeys("-x y;"))
			require.NoError(t, keys.SendNamedKey("Up"))
			require.NoError(t, keys.SendEnter())
			require.NoError(t, keys.Close())
			sent := called()
			assert.NotContains(t, sent, " -C ", "insert mode")
			for _, want := range []string{"send-keys -t s:2 -l -- -x y\\;\n", "send-keys -t s:2 -- Up\n", "send-keys -t s:2 Enter\n"} {
				assert.Contains(t, sent, want)
			}
		})
	}
}

// A tmux that hangs must not delay every session in turn.
func TestAHungTmuxIsAskedOnce(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	binary := filepath.Join(dir, "tmux")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\necho x >> '"+calls+"'\nexec sleep 30\n"), 0o755)) // #nosec G306 -- test helper must be executable
	socket := "hung-" + filepath.Base(dir)
	setSocketBinariesForTest(t, map[string]string{socket: binary})
	for range 3 {
		assert.True(t, controlClientsCrashServer(socket))
	}
	log, err := os.ReadFile(calls) // #nosec G304 -- test file
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(log), "x"))
}
