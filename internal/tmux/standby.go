package tmux

import (
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// A marker is installed in the new-session command queue, never reapplied
// by ConfigureStatusBar or a later restart.
func (s *Session) MarkStandby(profile string) {
	s.StandbyMarker = fmt.Sprintf("%x:%d:%s", sha256.Sum256([]byte(profile)), os.Getpid(), s.InstanceID)
}

// Only accept a live pane that has never been opened by a tmux client.
func (s *Session) StandbyUntouched() bool {
	if s.StandbyMarker == "" {
		return false
	}
	out, err := s.runBoundedOutput("display-message", "-p", "-t", "="+s.Name+":", "#{@agentdeck_ready}|#{session_attached}|#{session_last_attached}|#{session_windows}|#{window_panes}|#{pane_dead}")
	return err == nil && strings.TrimSpace(string(out)) == s.StandbyMarker+"|0||1|1|0"
}

func (s *Session) ClaimStandby() error {
	if !s.StandbyUntouched() {
		return fmt.Errorf("standby session changed")
	}
	return s.releaseStandby()
}

// Stop hiding a standby that somebody opened directly. Never kill a pane
// that may now contain user work, or clear a different owner's marker.
func (s *Session) ExposeTouchedStandby() {
	if s.StandbyMarker == "" {
		return
	}
	out, err := s.runBoundedOutput("display-message", "-p", "-t", "="+s.Name+":", "#{@agentdeck_ready}")
	if err == nil && strings.TrimSpace(string(out)) == s.StandbyMarker {
		_ = s.releaseStandby()
	}
}

func (s *Session) releaseStandby() error {
	if err := s.runBoundedRun("set-option", "-u", "-t", "="+s.Name+":", "@agentdeck_ready"); err != nil {
		return err
	}
	s.StandbyMarker = ""
	return nil
}

var standbyID = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

func validStandbyTarget(target, id string) bool {
	if !strings.HasPrefix(target, "$") || !standbyID.MatchString(id) {
		return false
	}
	_, err := strconv.ParseUint(strings.TrimPrefix(target, "$"), 10, 64)
	return err == nil
}

// Reap only this profile's marked, unsaved sessions whose owner process
// has gone away. Target tmux IDs, never a recycled name or prefix match.
func ReapStandby(profile string, unsaved func(string) bool) {
	socket := DefaultSocketName()
	out, err := runBoundedOutput(socket, "list-sessions", "-F", "#{session_id} #{@agentdeck_ready}")
	if err != nil {
		return
	}
	prefix := fmt.Sprintf("%x:", sha256.Sum256([]byte(profile)))
	for _, line := range strings.Split(string(out), "\n") {
		target, mark, ok := strings.Cut(line, " ")
		if !ok || !strings.HasPrefix(mark, prefix) {
			continue
		}
		owner, id, ok := strings.Cut(strings.TrimPrefix(mark, prefix), ":")
		pid, err := strconv.Atoi(owner)
		if !ok || err != nil || pid <= 0 || syscall.Kill(pid, 0) != syscall.ESRCH || !unsaved(id) {
			continue
		}
		// Target IDs come from tmux, but a marker with newlines can
		// introduce extra records. Verify identity again in the command queue.
		if !validStandbyTarget(target, id) {
			continue
		}
		match := "#{==:#{@agentdeck_ready}," + mark + "}"
		_, _ = runBoundedOutput(socket, "if-shell", "-F", "-t", target,
			"#{&&:"+match+",#{==:#{session_last_attached}|#{session_attached}|#{session_windows}|#{window_panes},|0|1|1}}", "kill-session -t "+target,
			"if-shell -F -t "+target+" '"+match+"' 'set-option -u -t "+target+" @agentdeck_ready'")

	}
}
