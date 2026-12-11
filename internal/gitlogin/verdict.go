package gitlogin

import "strings"

// Outcome is what a caller knows of a finished run when it asks whether the run's failure was a
// git login the box blocked ([Login.Blocked]).
type Outcome struct {
	// ExitCode is the run's exit code; zero is a success, never a blocked login.
	ExitCode int
	// Confined reports that the run executed inside the confinement fence.
	Confined bool
	// TimedOut reports that the run was stopped at its timeout.
	TimedOut bool
	// Output is what the run printed, stdout and stderr together.
	Output string
	// RanNetworkVerb reports that the line ran a git verb that talks to a remote (a push, pull or
	// fetch), as the caller's own command reading decides.
	RanNetworkVerb bool
}

// loginFailureTexts are git's own words for a login it could not ask for: the username prompt it
// could not read, and the prompt GIT_TERMINAL_PROMPT=0 turned off.
var loginFailureTexts = []string{"could not read Username", "terminal prompts disabled"}

// otherFailurePrefixes open the lines git writes for a failure that is not a login — a fatal
// error, an error, a rejected ref — read on a line with its leading space trimmed.
var otherFailurePrefixes = []string{"fatal:", "error:", "! [rejected]"}

// Blocked reports whether a failed run is a git login the box made impossible: a confined run
// whose output carries git's login-failure text, or — on a non-zero exit that was not a timeout —
// a run whose login env turned prompts off (l.PromptOff: Git Credential Manager skipped, terminal
// prompts off) where the line ran a git network verb and the output names no other failure. The
// verb-only arm covers a line that discarded git's stderr, and stays with the prompt-off because
// only there is a silent failure of a network verb known to be a login; a timeout needs the login
// text, since a fetch that ran out of time while transferring is no login failure.
func (l Login) Blocked(o Outcome) bool {
	if o.ExitCode == 0 {
		return false
	}
	if o.Confined {
		for _, text := range loginFailureTexts {
			if strings.Contains(o.Output, text) {
				return true
			}
		}
	}
	return l.PromptOff && o.RanNetworkVerb && !o.TimedOut && !hasOtherFailureLine(o.Output)
}

// hasOtherFailureLine reports whether output carries a line git writes for a failure other than
// a login (otherFailurePrefixes).
func hasOtherFailureLine(output string) bool {
	for line := range strings.Lines(output) {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range otherFailurePrefixes {
			if strings.HasPrefix(trimmed, prefix) {
				return true
			}
		}
	}
	return false
}
