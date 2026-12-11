package gitlogin_test

import (
	"slices"
	"testing"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/gitlogin"
)

func TestConfinedEnv(t *testing.T) {
	t.Parallel()
	gcm := []gitconfigkeys.CredentialHelper{{Key: "credential.helper", Value: "manager"}}
	cases := []struct {
		name      string
		helpers   []gitconfigkeys.CredentialHelper
		environ   []string
		wantEnv   []string
		wantLogin gitlogin.Login
	}{
		{
			name:    "no helpers read gives the askpass reset only",
			wantEnv: []string{"GIT_ASKPASS=", "SSH_ASKPASS="},
		},
		{
			name:    "no Git Credential Manager gives the askpass reset only",
			helpers: []gitconfigkeys.CredentialHelper{{Key: "credential.helper", Value: "store"}},
			wantEnv: []string{"GIT_ASKPASS=", "SSH_ASKPASS="},
		},
		{
			name:    "Git Credential Manager gives the askpass reset, the override and prompt-off",
			helpers: gcm,
			wantEnv: []string{
				"GIT_ASKPASS=", "SSH_ASKPASS=",
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_COUNT=1",
				"GIT_TERMINAL_PROMPT=0",
			},
			wantLogin: gitlogin.Login{PromptOff: true},
		},
		{
			name:    "a malformed inherited GIT_CONFIG_COUNT gives the askpass reset only",
			helpers: gcm,
			environ: []string{"GIT_CONFIG_COUNT=two"},
			wantEnv: []string{"GIT_ASKPASS=", "SSH_ASKPASS="},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env, login := gitlogin.ConfinedEnv(tt.helpers, tt.environ)

			if !slices.Equal(env, tt.wantEnv) {
				t.Errorf("env:\n got %q\nwant %q", env, tt.wantEnv)
			}
			if login != tt.wantLogin {
				t.Errorf("login = %+v, want %+v", login, tt.wantLogin)
			}
		})
	}
}
