package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// The footer's effort word (pure)
// ----------------------------------------------------------------------------

// The footer states the level the NEXT request will actually carry, and it resolves it in the one
// order ADR 0060 fixed: session override ▸ profile ▸ the server's own reported default ▸ "auto".
// The bottom rung is not a level at all — a /props sighting proves the dial exists and names
// neither a vocabulary nor a default, so the honest word is that the model decides.
//
// Unsupported is the one case that answers with no word at all: the segment must be present exactly
// when /effort is, so the footer and the command menu can never disagree about whether this model
// has a dial.
func TestFooterEffortLabelResolvesTheLayers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		override        domain.ThinkingEffort
		profile         domain.ThinkingEffort
		reportedDefault string
		supported       bool
		want            string
		wantShow        bool
	}{
		{
			name:            "the session override outranks both layers under it",
			override:        domain.EffortHigh,
			profile:         domain.EffortLow,
			reportedDefault: "medium",
			supported:       true,
			want:            "high",
			wantShow:        true,
		},
		{
			name:            "the profile's own setting stands when no override does",
			profile:         domain.EffortLow,
			reportedDefault: "medium",
			supported:       true,
			want:            "low",
			wantShow:        true,
		},
		{
			name:            "the server's reported default stands under both session layers",
			reportedDefault: "medium",
			supported:       true,
			want:            "medium",
			wantShow:        true,
		},
		{
			name:      "a supported dial nothing has named a level for reads auto",
			supported: true,
			want:      effortAutoLabel,
			wantShow:  true,
		},
		{
			name:            "an unsupported dial has no word, whatever the layers say",
			override:        domain.EffortHigh,
			profile:         domain.EffortLow,
			reportedDefault: "medium",
			want:            "",
			wantShow:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, show := footerEffortLabel(tt.override, tt.profile, tt.reportedDefault, tt.supported)

			if got != tt.want || show != tt.wantShow {
				t.Errorf("footerEffortLabel(%q, %q, %q, %t) = (%q, %t), want (%q, %t)",
					tt.override, tt.profile, tt.reportedDefault, tt.supported, got, show, tt.want, tt.wantShow)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The footer segment (composed)
// ----------------------------------------------------------------------------

// The word lands in the run BETWEEN the model and the workdir — the line reads outward-in, and how
// hard the model is asked to think belongs on the upstream side of it. A model whose server
// advertises no dial contributes no word: the segment leaves with its separator, and the rest of
// the run closes over the gap exactly as it does for any segment nothing has named.
func TestFooterShowsTheEffortSegmentOnlyWhenDialled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		effort  domain.EffortSupport
		wantRun string
	}{
		{
			name: "a dialled model states its resolved effort between model and workdir",
			effort: domain.EffortSupport{
				Supported: true,
				Dialect:   domain.EffortDialectReasoning,
				Efforts:   []string{"low", "medium", "high"},
				Default:   "medium",
			},
			wantRun: "test-host ✦ test-model ✦ high ✦ " + filepath.FromSlash("/ws/proj"),
		},
		{
			name:    "a model with no dial keeps the run it always had",
			wantRun: "test-host ✦ test-model ✦ " + filepath.FromSlash("/ws/proj"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := testOpts
			opts.Workspace = "/ws/proj"
			serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
			m := newTestModelEng(t, &fakeEngine{effortProfile: domain.EffortHigh}, opts)
			beat := upBeat("test-model", 32768)
			beat.EffortSupport = tt.effort

			m = foldBeatMsg(t, m, beat)

			footer := ansiPattern.ReplaceAllString(m.footerContent(120), "")
			if !strings.Contains(footer, tt.wantRun) {
				t.Errorf("footer = %q, want the run %q", footer, tt.wantRun)
			}
		})
	}
}

// While the engine holds reasoning off after a stall the footer says `off`, not the user's level, and
// goes back to that level once the engine lets go. A model that always reasons keeps its level: it
// reasons whatever the engine asks for. A model with no dial still shows no word.
func TestFooterShowsOffWhileReasoningIsPaused(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		support  domain.EffortSupport
		wantRun  string // the footer's run while paused
		wantThen string // and once the pause is over
	}{
		{name: "a model with an off switch", support: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
			wantRun: "test-model ✦ off ✦ ", wantThen: "test-model ✦ high ✦ "},
		{name: "a model that always reasons", support: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectReasoning, Mandatory: true},
			wantRun: "test-model ✦ high ✦ ", wantThen: "test-model ✦ high ✦ "},
		{name: "a model with no dial",
			wantRun: "test-model ✦ " + filepath.FromSlash("/ws/proj"), wantThen: "test-model ✦ " + filepath.FromSlash("/ws/proj")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := testOpts
			opts.Workspace = "/ws/proj"
			serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
			eng := &fakeEngine{effortProfile: domain.EffortHigh, isReasoningPaused: true}
			m := newTestModelEng(t, eng, opts)
			beat := upBeat("test-model", 32768)
			beat.EffortSupport = tt.support
			m = foldBeatMsg(t, m, beat)

			if footer := ansiPattern.ReplaceAllString(m.footerContent(120), ""); !strings.Contains(footer, tt.wantRun) {
				t.Errorf("paused footer = %q, want the run %q", footer, tt.wantRun)
			}
			eng.mu.Lock()
			eng.isReasoningPaused = false
			eng.mu.Unlock()
			if footer := ansiPattern.ReplaceAllString(m.footerContent(120), ""); !strings.Contains(footer, tt.wantThen) {
				t.Errorf("footer after the pause = %q, want the run %q", footer, tt.wantThen)
			}
		})
	}
}

// A level picked while the engine holds reasoning off is kept, and the note says when it applies
// rather than claiming the next request carries it. It names the file change only where one brings
// reasoning back, which `reasoning-off-until-exchange-end` stops.
func TestEffortNoteSaysReasoningIsPaused(t *testing.T) {
	t.Parallel()

	const reason = "after a reply that was all or nearly all reasoning, apogee asks for reasoning off until then"
	tests := []struct {
		name             string
		isPausedUntilEnd bool
		wantSuffix       string
	}{
		{name: "until the next file change",
			wantSuffix: ") — applies after the next file change or the end of this exchange: " + reason},
		{name: "until the exchange ends", isPausedUntilEnd: true,
			wantSuffix: ") — applies after the end of this exchange: " + reason},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			eng := &fakeEngine{
				effortProfile: domain.EffortLow, isReasoningPaused: true, isPausedUntilEnd: tt.isPausedUntilEnd,
			}
			m := step(t, openEffortPicker(t, eng, dialledEffort()), keyEnter())

			if got := eng.effortsSet(); len(got) != 1 {
				t.Errorf("SetEffortOverride calls = %v, want the picked level", got)
			}
			if got := lastNote(m); !strings.HasPrefix(got, "thinking effort: ") || !strings.HasSuffix(got, tt.wantSuffix) {
				t.Errorf("note = %q, want the resolution ending in %q", got, tt.wantSuffix)
			}
		})
	}
}

// /effort on a dialled model opens the popup and returns: the pane is laid out by Update's tail
// (doc.go, "an arm mutates").
func TestEffortPickerIsSettledByTheTail(t *testing.T) {
	t.Parallel()
	m := openEffortPicker(t, &fakeEngine{}, dialledEffort())
	if !m.picker.open || m.picker.kind != pickerEffort {
		t.Fatalf("precondition: picker = {open:%v kind:%v}, want the effort popup", m.picker.open, m.picker.kind)
	}
	assertSettled(t, m)
}
