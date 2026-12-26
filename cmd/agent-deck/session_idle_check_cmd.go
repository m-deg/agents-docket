package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// handleSessionIdleCheck reports whether a session is idle at an empty prompt,
// and otherwise everything that stopping it now would interrupt or lose. A
// program that replaces sessions asks this first.
func handleSessionIdleCheck(profile string, args []string) {
	fs := flag.NewFlagSet("session idle-check", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, "Output as JSON")
	fs.Usage = func() {
		fmt.Println("Usage: agent-deck session idle-check [id|title] [--json]")
		fmt.Println()
		fmt.Println("Report whether a session is idle at an empty prompt. Otherwise list what stopping it")
		fmt.Println("now would interrupt or lose: an attached terminal, running or background work, an open")
		fmt.Println("dialog, queued or half-typed input, or a timer Claude has set. Changes nothing.")
		fmt.Println("If no ID is provided, auto-detects the current session.")
		fmt.Println()
		fmt.Println("Options:")
		fs.PrintDefaults()
	}
	if err := parseCLIFlags(fs, normalizeArgs(fs, args)); err != nil {
		exitCLI(1)
	}
	out := NewCLIOutput(*jsonOutput, false)

	instances, releaseStore, err := openSessionInstances(profile)
	defer releaseStore()
	if err != nil {
		out.Error(err.Error(), ErrCodeNotFound)
		exitCLI(1)
	}
	inst, errMsg, errCode := ResolveSessionOrCurrent(fs.Arg(0), instances)
	if inst == nil {
		out.Error(errMsg, errCode)
		if errCode == ErrCodeNotFound {
			exitCLI(2)
		}
		exitCLI(1)
		return // unreachable, satisfies staticcheck SA5011
	}
	refreshLiveStatus([]*session.Instance{inst})
	blockers := append([]string{}, inst.IdleBlockers()...)
	human := "idle at an empty prompt"
	if len(blockers) > 0 {
		human = "not idle: " + strings.Join(blockers, ", ")
	}
	out.Print(fmt.Sprintf("%s: %s\n", inst.Title, human), map[string]interface{}{
		"id":       inst.ID,
		"title":    inst.Title,
		"idle":     len(blockers) == 0,
		"blockers": blockers,
	})
}
