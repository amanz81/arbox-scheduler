package main

import (
	"strings"
	"testing"

	"arbox-scheduler/internal/config"
)

// /setup multi-mark semantics: first mark is the day's primary, further
// marks are extras (additional same-day bookings) — never replacements.

func tueSetupSession() *setupSession {
	return &setupSession{
		Version: 1,
		Candidates: map[string][]setupCandidate{
			"tuesday": {
				{Time: "09:00", Category: "Weightlifting- Hall B", Label: "09:00 Weightlifting- Hall B"},
				{Time: "21:00", Category: "Yoga- Hall A", Label: "21:00 Yoga- Hall A"},
			},
		},
		Picks: map[string][]int{},
	}
}

func TestTogglePickPrimaryAndExtra(t *testing.T) {
	s := tueSetupSession()

	if got := togglePick(s, "tuesday", 0); got != "selected" {
		t.Fatalf("first tap: got %q, want selected", got)
	}
	if got := togglePick(s, "tuesday", 1); got != "added as extra" {
		t.Fatalf("second tap: got %q, want 'added as extra' (must NOT replace the primary)", got)
	}
	if p := s.Picks["tuesday"]; len(p) != 2 || p[0] != 0 || p[1] != 1 {
		t.Fatalf("picks after two taps = %v, want [0 1]", p)
	}
	if got := togglePick(s, "tuesday", 1); got != "extra removed" {
		t.Fatalf("unmark extra: got %q, want 'extra removed'", got)
	}
	if p := s.Picks["tuesday"]; len(p) != 1 || p[0] != 0 {
		t.Fatalf("picks after removing extra = %v, want [0] (primary untouched)", p)
	}
	_ = togglePick(s, "tuesday", 1) // add the extra back
	if got := togglePick(s, "tuesday", 0); got != "cleared (rest day)" {
		t.Fatalf("unmark primary: got %q, want day cleared (old radio clear, extended)", got)
	}
	if p := s.Picks["tuesday"]; len(p) != 0 {
		t.Fatalf("picks after clearing primary = %v, want empty", p)
	}
}

func TestBuildDayConfigForKeyPrimaryAndExtra(t *testing.T) {
	s := tueSetupSession()
	s.Picks["tuesday"] = []int{0, 1}
	dc, err := buildDayConfigForKey(s, "tuesday")
	if err != nil {
		t.Fatalf("buildDayConfigForKey: %v", err)
	}
	if !dc.Enabled {
		t.Fatal("day should be enabled")
	}
	if len(dc.Options) != 1 || dc.Options[0].Time != "09:00" {
		t.Fatalf("Options = %+v, want exactly the 09:00 primary", dc.Options)
	}
	if len(dc.ExtraOptions) != 1 || dc.ExtraOptions[0].Time != "21:00" || dc.ExtraOptions[0].Category != "Yoga- Hall A" {
		t.Fatalf("ExtraOptions = %+v, want the 21:00 Yoga extra", dc.ExtraOptions)
	}
}

func TestBuildDayMapFromSessionPrimaryAndExtra(t *testing.T) {
	s := tueSetupSession()
	s.Picks["tuesday"] = []int{0, 1}
	m, err := buildDayMapFromSession(s)
	if err != nil {
		t.Fatalf("buildDayMapFromSession: %v", err)
	}
	dc := m["tuesday"]
	if len(dc.Options) != 1 || len(dc.ExtraOptions) != 1 || dc.ExtraOptions[0].Time != "21:00" {
		t.Fatalf("tuesday = %+v, want 1 option + 1 extra (21:00)", dc)
	}
}

func TestSeedSetupPicksIncludesExtras(t *testing.T) {
	cfg := &config.Config{Days: map[string]config.DayConfig{
		"tuesday": {
			Enabled:      true,
			Options:      []config.ClassOption{{Time: "09:00", Category: "Weightlifting"}},
			ExtraOptions: []config.ClassOption{{Time: "21:00", Category: "Yoga"}},
		},
	}}
	cands := map[string][]setupCandidate{
		"tuesday": {
			{Time: "09:00", Category: "Weightlifting- Hall B"},
			{Time: "21:00", Category: "Yoga- Hall A"},
		},
	}
	picks := seedSetupPicksFromConfig(cfg, cands)
	if p := picks["tuesday"]; len(p) != 2 || p[0] != 0 || p[1] != 1 {
		t.Fatalf("seeded picks = %v, want [0 1] (primary first, then the Yoga extra)", p)
	}
}

func TestBuildSetupInlineKeyboardMarksPrimaryAndExtraWithCheck(t *testing.T) {
	row := []setupCandidate{
		{Time: "09:00", Category: "Weightlifting- Hall B", Label: "09:00 Weightlifting- Hall B"},
		{Time: "21:00", Category: "Yoga- Hall A", Label: "21:00 Yoga- Hall A"},
	}
	kb, err := buildSetupInlineKeyboard("tuesday", row, []int{0, 1}, "08 Dec", setupModePersistent, false)
	if err != nil {
		t.Fatalf("buildSetupInlineKeyboard: %v", err)
	}
	if len(kb) == 0 || len(kb[0]) != 2 {
		t.Fatalf("keyboard = %+v, want first row with both candidate buttons", kb)
	}
	// Primary and extra carry the SAME plain checkmark — the distinction
	// lives only in the day's summary line.
	if !strings.HasPrefix(kb[0][0]["text"], "✓ ") {
		t.Fatalf("primary button = %q, want ✓ prefix", kb[0][0]["text"])
	}
	if !strings.HasPrefix(kb[0][1]["text"], "✓ ") {
		t.Fatalf("extra button = %q, want plain ✓ prefix (no special symbol)", kb[0][1]["text"])
	}
}

func TestSetupDaySummaryLine(t *testing.T) {
	s := tueSetupSession()
	if got := setupDaySummaryLine("tuesday", s); got != "Nothing selected — rest day" {
		t.Fatalf("empty day summary = %q, want rest-day line", got)
	}
	s.Picks["tuesday"] = []int{0, 1}
	want := "Saved: 09:00 Weightlifting- Hall B + 21:00 Yoga- Hall A (extra)"
	if got := setupDaySummaryLine("tuesday", s); got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
}

func TestMergeInvisibleExtras(t *testing.T) {
	yoga := config.ClassOption{Time: "21:00", Category: "Yoga"}
	s := tueSetupSession()
	s.PlanSnapshot = map[string]*config.DayConfig{
		"tuesday": {Enabled: true, ExtraOptions: []config.ClassOption{yoga}},
	}
	// Yoga IS among the candidates → picks govern; nothing merged.
	if got := mergeInvisibleExtras(s, "tuesday", nil); len(got) != 0 {
		t.Fatalf("visible extra merged = %+v, want none (picks govern visible candidates)", got)
	}
	// Yoga NOT among the candidates (not published in the setup horizon)
	// → the saved extra must survive the save.
	s2 := tueSetupSession()
	s2.Candidates["tuesday"] = s2.Candidates["tuesday"][:1]
	s2.PlanSnapshot = s.PlanSnapshot
	got := mergeInvisibleExtras(s2, "tuesday", nil)
	if len(got) != 1 || got[0] != yoga {
		t.Fatalf("invisible extra merge = %+v, want [%+v] preserved", got, yoga)
	}
}

func TestSummarizePicksShowsExtra(t *testing.T) {
	s := tueSetupSession()
	s.Picks["tuesday"] = []int{0, 1}
	sum := summarizePicks(s)
	if !strings.Contains(sum, "09:00") || !strings.Contains(sum, "21:00 Yoga- Hall A (extra)") {
		t.Fatalf("summary = %q, want primary plus '21:00 ... (extra)'", sum)
	}
}
