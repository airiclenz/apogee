package skills

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// The repository's own skills (ADR 0098 §2) are canonical under <repo>/.apogee/skills and load
// as project skills from the Project root: that anchor is never flag-gated. With
// UseProjectSkills on, the Project root's .claude/skills is scanned too, and the pointer files
// there that let Claude Code reach the same two skills lose to their .apogee/skills copies — each
// recorded as shadowed, never offered twice and never a failed load. The two ids are pinned
// because the owner's personal /cut-release and /release-notes stand aside only when the workspace
// ships a skill whose id starts with "release-" or "release-notes-", so renaming either breaks
// that guard.
func TestRepoReleaseSkillsLoad(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	cat, _ := Load(Sources{ProjectRoot: root, UseProjectSkills: true}) // shadow records join the soft error

	if failed := FailedLines(cat.Skipped()); len(failed) != 0 {
		t.Fatalf("FailedLines = %v, want no failed skill", failed)
	}
	var shadowed []string
	for _, sk := range cat.Skipped() {
		var shadow ShadowedError
		if !errors.As(sk.Err, &shadow) {
			t.Errorf("skip %+v is not a ShadowedError", sk)
			continue
		}
		id := filepath.Base(filepath.Dir(sk.Path))
		if want := filepath.Join(root, ".apogee", "skills", id, "SKILL.md"); shadow.By != want {
			t.Errorf("%s shadowed by %q, want its .apogee/skills copy %q", sk.Path, shadow.By, want)
		}
		shadowed = append(shadowed, sk.Path)
	}
	slices.Sort(shadowed)
	wantShadowed := []string{
		filepath.Join(root, ".claude", "skills", "release-apogee", "SKILL.md"),
		filepath.Join(root, ".claude", "skills", "release-notes-apogee", "SKILL.md"),
	}
	if !slices.Equal(shadowed, wantShadowed) {
		t.Errorf("shadowed copies = %v, want only the .claude/skills pointers %v", shadowed, wantShadowed)
	}
	var ids []string
	for _, s := range cat.List() {
		ids = append(ids, s.ID)
		if s.Body == "" {
			t.Errorf("skill %q has an empty Body", s.ID)
		}
	}
	slices.Sort(ids)
	if want := []string{"release-apogee", "release-notes-apogee"}; !slices.Equal(ids, want) {
		t.Errorf("repo skill ids = %v, want %v", ids, want)
	}
}
