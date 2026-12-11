package gitlogin_test

import (
	"testing"

	"github.com/airiclenz/apogee/internal/gitlogin"
)

// TestBlocked pins when a failed run reads as a git login the box blocked: git's login-failure
// text on a confined run, whether or not prompts were turned off; or, with prompts off, a git
// network verb on a non-zero exit that was not a timeout and whose output names no other failure.
func TestBlocked(t *testing.T) {
	t.Parallel()
	const loginFailure = "fatal: could not read Username for 'https://example.test': terminal prompts disabled\n"
	promptOff := gitlogin.Login{PromptOff: true}
	cases := []struct {
		name    string
		login   gitlogin.Login
		outcome gitlogin.Outcome
		want    bool
	}{
		{"login failure text", promptOff, gitlogin.Outcome{
			ExitCode: 128, Confined: true, Output: loginFailure, RanNetworkVerb: true}, true},
		{"login failure text from a line with no network verb", promptOff, gitlogin.Outcome{
			ExitCode: 128, Confined: true, Output: loginFailure}, true},
		{"network verb with empty output", promptOff, gitlogin.Outcome{
			ExitCode: 128, Confined: true, RanNetworkVerb: true}, true},
		{"timed out with login failure text", promptOff, gitlogin.Outcome{
			ExitCode: -1, Confined: true, TimedOut: true, Output: loginFailure, RanNetworkVerb: true}, true},
		{"rejected push", promptOff, gitlogin.Outcome{
			ExitCode: 1, Confined: true, RanNetworkVerb: true,
			Output: " ! [rejected]        main -> main (fetch first)\nerror: failed to push some refs to 'origin'\n"}, false},
		{"network verb with another fatal error", promptOff, gitlogin.Outcome{
			ExitCode: 128, Confined: true, RanNetworkVerb: true,
			Output: "fatal: 'origin' does not appear to be a git repository\n"}, false},
		{"confined login failure text without prompt-off", gitlogin.Login{}, gitlogin.Outcome{
			ExitCode: 128, Confined: true, Output: loginFailure, RanNetworkVerb: true}, true},
		{"network verb with empty output without prompt-off", gitlogin.Login{}, gitlogin.Outcome{
			ExitCode: 128, Confined: true, RanNetworkVerb: true}, false},
		{"confined network verb without prompt-off and a failing test", gitlogin.Login{}, gitlogin.Outcome{
			ExitCode: 1, Confined: true, RanNetworkVerb: true, Output: "--- FAIL: TestPush (0.00s)\nFAIL\n"}, false},
		{"confined network verb without prompt-off and a merge conflict", gitlogin.Login{}, gitlogin.Outcome{
			ExitCode: 1, Confined: true, RanNetworkVerb: true,
			Output: "CONFLICT (content): Merge conflict in main.go\nAutomatic merge failed; fix conflicts and then commit the result.\n"}, false},
		{"unconfined login failure text", gitlogin.Login{}, gitlogin.Outcome{
			ExitCode: 128, Output: loginFailure, RanNetworkVerb: true}, false},
		{"timed-out network verb with progress output and no login text", promptOff, gitlogin.Outcome{
			ExitCode: -1, Confined: true, TimedOut: true, RanNetworkVerb: true,
			Output: "remote: Counting objects:  10% (1/10)\n"}, false},
		{"empty output from a line with no network verb", promptOff, gitlogin.Outcome{
			ExitCode: 1, Confined: true}, false},
		{"clean exit", promptOff, gitlogin.Outcome{
			Confined: true, RanNetworkVerb: true, Output: "abc123\trefs/heads/main\n"}, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.login.Blocked(tt.outcome)

			if got != tt.want {
				t.Errorf("Blocked(%+v) with %+v = %v, want %v", tt.outcome, tt.login, got, tt.want)
			}
		})
	}
}
