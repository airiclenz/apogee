package gitexec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
)

// childEnvMarker is a variable no hardened git environment carries (SafeEnv's allowlist drops
// it), so seeing it in the child proves the reader handed its caller's environ through whole.
const childEnvMarker = "APOGEE_CHILD_CONFIG_MARKER"

// TestHost_ChildConfigReaderRunsGitWithTheCallersEnvironment pins the read a confined spawn makes
// before its child starts: git is the Host's own lookup, it runs in dir with environ as its whole
// environment — a variable the hardened env would drop reaches it, and none of the hardening's
// own (GIT_CONFIG_NOSYSTEM) is added — and what it printed on stdout comes back as it was.
func TestHost_ChildConfigReaderRunsGitWithTheCallersEnvironment(t *testing.T) {
	posixScriptHost(t)

	fakeGit := writeFakeGit(t, t.TempDir(), "#!/bin/sh\n"+
		"printf 'dir=%s\\n' \"$(pwd -P)\"\n"+
		"printf 'marker=%s\\n' \"${"+childEnvMarker+"-unset}\"\n"+
		"printf 'nosystem=%s\\n' \"${GIT_CONFIG_NOSYSTEM-unset}\"\n"+
		"printf 'args=%s\\n' \"$*\"\n")
	workspace := t.TempDir()
	dir := t.TempDir()
	read := fakeGitHost(fakeGit).ChildConfigReader(domain.ConfinementBox{WorkspaceRoot: workspace})

	output, err := read(context.Background(), dir, []string{childEnvMarker + "=reached"},
		[]string{"config", "--get-all", "credential.helper"})
	if err != nil {
		t.Fatalf("read err = %v, want nil", err)
	}

	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve dir: %v", err)
	}
	want := "dir=" + realDir + "\n" +
		"marker=reached\n" +
		"nosystem=unset\n" +
		"args=config --get-all credential.helper\n"
	if string(output) != want {
		t.Errorf("output =\n%s\nwant\n%s", output, want)
	}
}

// TestHost_ChildConfigReaderReportsNoReadOnFailure pins that every way the read can fail — no git,
// a git the exec fence refuses, a non-zero exit, a listing past the output cap — is an error, so
// the spawner applies nothing on the strength of it.
func TestHost_ChildConfigReaderReportsNoReadOnFailure(t *testing.T) {
	posixScriptHost(t)

	t.Run("an absent git", func(t *testing.T) {
		host := gitexec.OS()
		host.Look = func(string) (string, error) { return "", errors.New("not found") }
		read := host.ChildConfigReader(domain.ConfinementBox{WorkspaceRoot: t.TempDir()})

		output, err := read(context.Background(), t.TempDir(), nil, []string{"config", "--list"})

		if err == nil || output != nil {
			t.Errorf("read = (%q, %v), want no output and an error", output, err)
		}
	})

	t.Run("a git inside the workspace", func(t *testing.T) {
		workspace := t.TempDir()
		ranMarker := filepath.Join(t.TempDir(), "ran")
		plantedGit := writeFakeGit(t, workspace, "#!/bin/sh\n: > '"+ranMarker+"'\n")
		read := fakeGitHost(plantedGit).ChildConfigReader(domain.ConfinementBox{WorkspaceRoot: workspace})

		output, err := read(context.Background(), workspace, nil, []string{"config", "--list"})

		if !errors.Is(err, security.ErrExecFromWritablePath) || output != nil {
			t.Errorf("read = (%q, %v), want no output and the exec fence's refusal", output, err)
		}
		if _, statErr := os.Stat(ranMarker); statErr == nil {
			t.Error("the planted git ran; the fence must refuse it before any spawn")
		}
	})

	t.Run("a non-zero exit", func(t *testing.T) {
		fakeGit := writeFakeGit(t, t.TempDir(), "#!/bin/sh\nprintf 'credential.helper=manager\\n'\nexit 3\n")
		read := fakeGitHost(fakeGit).ChildConfigReader(domain.ConfinementBox{WorkspaceRoot: t.TempDir()})

		output, err := read(context.Background(), t.TempDir(), nil, []string{"config", "--list"})

		if err == nil || output != nil {
			t.Errorf("read = (%q, %v), want no output and an error", output, err)
		}
	})

	t.Run("a listing past the output cap", func(t *testing.T) {
		// 512 KiB — twice subprocess.MaxSubprocessOutputBytes.
		fakeGit := writeFakeGit(t, t.TempDir(), "#!/bin/sh\n"+
			"line=0123456789012345678901234567890123456789012345678901234567890123\n"+
			"n=0\nwhile [ $n -lt 8192 ]; do printf '%s' \"$line\"; n=$((n+1)); done\n")
		read := fakeGitHost(fakeGit).ChildConfigReader(domain.ConfinementBox{WorkspaceRoot: t.TempDir()})

		output, err := read(context.Background(), t.TempDir(), nil, []string{"config", "--list"})

		if err == nil || output != nil {
			t.Errorf("read = (%d bytes, %v), want no output and an error", len(output), err)
		}
		if err != nil && !strings.Contains(err.Error(), "overran") {
			t.Errorf("err = %v, want the output-cap overrun named", err)
		}
	})
}
