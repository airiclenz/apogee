package tools

import "testing"

// TestRedactSecretsReplacesEveryConfiguredValue pins the output-side half of the credential
// scrub over resolved values. The rows that matter are the ones a naive implementation gets wrong:
// a secret that is a PREFIX of another must not be replaced first — that would leave the longer
// value's tail in the clear, which is worse than not redacting at all because the text now looks
// scrubbed — whatever order the caller handed the values in, and an empty value must contribute
// nothing, since an empty needle matches at every position and would turn the whole text into
// markers. Which values make the set (unset, blank or short sources) is the set builder's
// question, pinned in internal/agent.
func TestRedactSecretsReplacesEveryConfiguredValue(t *testing.T) {
	t.Parallel()

	// The shorter value first, so the row proves the function orders the set itself, and an empty
	// value rides along: an empty entry is never permission to redact everything.
	values := []string{"sk-live-42", "sk-live-42-extended", ""}

	tests := []struct {
		name   string
		values []string
		in     string
		want   string
	}{
		{
			name:   "the longer value is replaced whole rather than left as a tail",
			values: values,
			in:     "Authorization: Bearer sk-live-42-extended",
			want:   "Authorization: Bearer [redacted]",
		},
		{
			name:   "both values are replaced where both appear",
			values: values,
			in:     "short sk-live-42 then long sk-live-42-extended",
			want:   "short [redacted] then long [redacted]",
		},
		{
			name:   "an empty value never matches",
			values: []string{""},
			in:     "an ordinary line of tool output",
			want:   "an ordinary line of tool output",
		},
		{
			name:   "text carrying no secret is returned unchanged",
			values: values,
			in:     "plain output with no credential in it",
			want:   "plain output with no credential in it",
		},
		{
			name:   "no values leaves the text alone",
			values: nil,
			in:     "sk-live-42 is not in the set",
			want:   "sk-live-42 is not in the set",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := RedactSecrets(tc.in, tc.values); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRedactSecretsLeavesTheCallersSliceAlone pins that ordering the set longest first happens on
// a copy: the engine's set is shared with whoever built it, and a redaction must not reorder it.
func TestRedactSecretsLeavesTheCallersSliceAlone(t *testing.T) {
	t.Parallel()

	values := []string{"sk-live-42", "sk-live-42-extended"}
	RedactSecrets("sk-live-42-extended", values)
	if values[0] != "sk-live-42" || values[1] != "sk-live-42-extended" {
		t.Errorf("values after RedactSecrets = %q, want the caller's order untouched", values)
	}
}
