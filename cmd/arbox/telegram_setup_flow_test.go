package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"arbox-scheduler/internal/config"
)

func TestOneTimeOverrideNote(t *testing.T) {
	cfg := &config.Config{Timezone: "Asia/Jerusalem"}
	sat, ok := nextWeekdayDate("saturday", cfg)
	if !ok {
		t.Fatal("nextWeekdayDate(saturday) not found")
	}
	key := sat.Format("2006-01-02")
	when := sat.Format("02 Jan")

	if got := oneTimeOverrideNote("saturday", cfg); got != "" {
		t.Fatalf("no overrides: got %q, want empty", got)
	}

	cfg.OneTimeOverrides = config.OneTimeOverrides{
		key: {Enabled: true, Options: []config.ClassOption{{Time: "17:00", Category: "CrossFit- Hall A"}}},
	}
	got := oneTimeOverrideNote("saturday", cfg)
	if !strings.Contains(got, "17:00 CrossFit- Hall A") || !strings.Contains(got, when) {
		t.Fatalf("enabled override note = %q, want time/category and %q", got, when)
	}

	cfg.OneTimeOverrides = config.OneTimeOverrides{
		key: {Enabled: false},
	}
	got = oneTimeOverrideNote("saturday", cfg)
	if !strings.Contains(got, "rest") || !strings.Contains(got, when) {
		t.Fatalf("disabled override note = %q, want rest and %q", got, when)
	}

	// An override for a different date must not leak into this weekday's note.
	cfg.OneTimeOverrides = config.OneTimeOverrides{
		"2030-01-05": {Enabled: false},
	}
	if got := oneTimeOverrideNote("saturday", cfg); got != "" {
		t.Fatalf("unrelated override: got %q, want empty", got)
	}
}

func TestSetupKeyboardRemoveOnceRow(t *testing.T) {
	row := []setupCandidate{
		{Label: "17:00 · Hall A", Time: "17:00", Category: "Hall A"},
	}
	countSx := func(kb [][]map[string]string) int {
		n := 0
		for _, r := range kb {
			for _, b := range r {
				if b["callback_data"] == "sx|saturday" {
					n++
				}
			}
		}
		return n
	}
	kb, err := buildSetupInlineKeyboard("saturday", row, nil, "05 Dec", setupModePersistent, false)
	if err != nil {
		t.Fatal(err)
	}
	if n := countSx(kb); n != 0 {
		t.Fatalf("no override saved: remove row present %d times, want 0", n)
	}
	kb, err = buildSetupInlineKeyboard("saturday", row, nil, "05 Dec", setupModeOnce, true)
	if err != nil {
		t.Fatal(err)
	}
	if n := countSx(kb); n != 1 {
		t.Fatalf("override saved: remove row present %d times, want 1", n)
	}
}

func TestRemoveOneTimeForDay(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	s := mkSetupSession("sunday")
	s.setDayMode("sunday", setupModeOnce)
	if _, _, err := autoSaveDay(cfgPath, "sunday", s); err != nil {
		t.Fatalf("autoSaveDay (once) failed: %v", err)
	}
	date := nextSundayISO(t)
	ovr := readOverridesMap(t)
	saved, ok := ovr[date]
	if !ok {
		t.Fatalf("override for %s not written: %v", date, ovr)
	}
	// Pretend the override predates the session (worst case for undo logic).
	s.OverrideSnapshot = map[string]*config.DayConfig{date: &saved}

	isoDate, err := removeOneTimeForDay(cfgPath, "sunday", s)
	if err != nil {
		t.Fatalf("removeOneTimeForDay failed: %v", err)
	}
	if isoDate != date {
		t.Fatalf("removed date = %q, want %q", isoDate, date)
	}
	if ovr := readOverridesMap(t); len(ovr) != 0 {
		t.Fatalf("overrides after removal = %v, want empty", ovr)
	}
	if s.dayMode("sunday") != setupModePersistent {
		t.Fatalf("mode after removal = %q, want persistent", s.dayMode("sunday"))
	}
	if s.OverrideSnapshot[date] != nil {
		t.Fatalf("snapshot after removal = %v, want nil (no resurrection)", s.OverrideSnapshot[date])
	}
	if _, err := os.Stat(userPlanOverlayPath()); !os.IsNotExist(err) {
		t.Errorf("removal must not write the weekly plan overlay")
	}
}
