package tmux

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VersionProbe returns the raw output of `tmux -V`, e.g. "tmux 3.6a".
type VersionProbe func() (string, error)

var versionWarningOnce sync.Once

// WarnIfVulnerableTmux prints a one-time stderr warning when the host tmux
// is known-vulnerable to the CONTROL_SHOULD_NOTIFY_CLIENT NULL-deref
// (tmux #4980, stability row S14, issue #737). No-op on non-macOS, no-op
// when AGENTDECK_SUPPRESS_TMUX_WARNING=1/true. Safe to call from main()
// unconditionally; gated by sync.Once so repeat invocations are free.
func WarnIfVulnerableTmux() {
	checkAndWarnTmuxVersion(defaultTmuxVersionProbe, os.Stderr, runtime.GOOS, os.Getenv("AGENTDECK_SUPPRESS_TMUX_WARNING"))
}

func checkAndWarnTmuxVersion(probe VersionProbe, w io.Writer, goos, suppress string) {
	versionWarningOnce.Do(func() {
		doCheckAndWarnTmuxVersion(probe, w, goos, suppress)
	})
}

func doCheckAndWarnTmuxVersion(probe VersionProbe, w io.Writer, goos, suppress string) {
	if goos != "darwin" {
		return
	}
	if suppress == "1" || suppress == "true" {
		return
	}
	raw, err := probe()
	if err != nil {
		return
	}
	ver := parseTmuxVersion(raw)
	if ver == "" || !isVulnerableTmuxVersion(ver) {
		return
	}
	fmt.Fprintf(w,
		"agent-deck: heads-up — your tmux (%s) has an unfixed control-mode NULL deref (tmux #4980) that can crash the server. "+
			"Agent Deck does not open such connections to it and checks sessions at intervals instead. tmux 3.7 has the fix. "+
			"Set AGENTDECK_SUPPRESS_TMUX_WARNING=1 to silence.\n",
		ver)
}

// defaultTmuxVersionProbe reads the host tmux's version, from the version
// cache when the binary has not changed (#3657).
func defaultTmuxVersionProbe() (string, error) {
	return cachedTmuxVersionRaw(defaultBinary())
}

var tmuxVersionRE = regexp.MustCompile(`^tmux\s+(\S+)`)

func parseTmuxVersion(raw string) string {
	m := tmuxVersionRE.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// ControlClientsCrash reports whether connecting a control client can crash the
// tmux that serves socketName. The server takes every session with it: on
// 2026-12-25 a 3.3a server ended 67 sessions this way. A variable so that tests
// can use control clients on the host's tmux.
var ControlClientsCrash = controlClientsCrashServer

const (
	serverVersionTimeout = 2 * time.Second
	serverVersionMaxAge  = time.Minute
)

var serverVersions = struct {
	mu   sync.Mutex
	read map[string]serverVersion
}{read: map[string]serverVersion{}}

type serverVersion struct {
	version string
	at      time.Time
}

// controlClientsCrashServer asks the running server, because the tmux program
// may have been replaced since it started. A server that does not say which
// version it is counts as one that crashes.
func controlClientsCrashServer(socketName string) bool {
	serverVersions.mu.Lock()
	defer serverVersions.mu.Unlock()
	known, ok := serverVersions.read[socketName]
	if !ok || time.Since(known.at) > serverVersionMaxAge {
		ctx, cancel := context.WithTimeout(context.Background(), serverVersionTimeout)
		defer cancel()
		out, err := tmuxExecContext(ctx, socketName, "display-message", "-p", "#{version}").Output()
		if err != nil && ctx.Err() == nil {
			return true // no server yet; a hung one is remembered, so it delays only one caller
		}
		known = serverVersion{version: strings.TrimSpace(string(out)), at: time.Now()}
		serverVersions.read[socketName] = known
	}
	_, _, _, isRelease := splitTmuxVersion(known.version)
	return known.version != "master" && (!isRelease || isVulnerableTmuxVersion(known.version))
}

// isVulnerableTmuxVersion reports whether the given tmux version is before 3.7,
// the first release with the fixes (881bec95, e5a2a25f, 31c93c48). 3.6b does not
// have them. Returns false for master/next (assumed patched) and for anything
// unparseable (don't warn on the unknown).
func isVulnerableTmuxVersion(ver string) bool {
	if ver == "" || ver == "master" || ver == "next" {
		return false
	}
	major, minor, _, ok := splitTmuxVersion(ver)
	return ok && (major < 3 || major == 3 && minor < 7)
}

func splitTmuxVersion(ver string) (major, minor int, letter string, ok bool) {
	parts := strings.SplitN(ver, ".", 2)
	if len(parts) != 2 {
		return 0, 0, "", false
	}
	m, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, "", false
	}
	tail := parts[1]
	i := 0
	for i < len(tail) && tail[i] >= '0' && tail[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, 0, "", false
	}
	n, err := strconv.Atoi(tail[:i])
	if err != nil {
		return 0, 0, "", false
	}
	return m, n, strings.ToLower(tail[i:]), true
}
