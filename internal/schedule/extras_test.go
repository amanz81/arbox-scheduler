package schedule

import (
	"testing"
	"time"

	"arbox-scheduler/internal/config"
)

// extrasScheduleCfg is the production Tuesday shape: 09:00 Weightlifting
// primary + 21:00 Yoga extra.
func extrasScheduleCfg(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{
		Timezone: "Asia/Jerusalem",
		Days: map[string]config.DayConfig{
			"tuesday": {
				Enabled:      true,
				Options:      []config.ClassOption{{Time: "09:00", Category: "Weightlifting Hall B"}},
				ExtraOptions: []config.ClassOption{{Time: "21:00", Category: "Yoga"}},
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func tuesdayOpts(opts []PlannedOption, day int) []PlannedOption {
	var out []PlannedOption
	for _, o := range opts {
		if o.Weekday == time.Tuesday && o.ClassStart.Day() == day {
			out = append(out, o)
		}
	}
	return out
}

// TestNextOptions_PrimaryPlusExtra: one Tuesday must yield TWO planned
// options — the primary and the extra — each with its own window.
func TestNextOptions_PrimaryPlusExtra(t *testing.T) {
	loc := mustLoc(t)
	cfg := extrasScheduleCfg(t)
	from := time.Date(2026, 4, 27, 12, 0, 0, 0, loc) // Monday noon
	opts, err := NextOptions(cfg, from, 3)
	if err != nil {
		t.Fatal(err)
	}
	tue := tuesdayOpts(opts, 28)
	if len(tue) != 2 {
		t.Fatalf("want primary+extra for Tuesday 28, got %d: %+v", len(tue), tue)
	}
	var primary, extra *PlannedOption
	for i := range tue {
		if tue[i].Extra {
			extra = &tue[i]
		} else {
			primary = &tue[i]
		}
	}
	if primary == nil || extra == nil {
		t.Fatalf("want one primary and one extra, got %+v", tue)
	}
	if primary.Time != "09:00" || primary.Category != "Weightlifting Hall B" {
		t.Errorf("primary wrong: %+v", *primary)
	}
	if extra.Time != "21:00" || extra.Category != "Yoga" {
		t.Errorf("extra wrong: %+v", *extra)
	}
	// Extra window: Tue 21:00 class, 24h lead → Mon 21:00.
	wantWin := time.Date(2026, 4, 27, 21, 0, 0, 0, loc)
	if !extra.WindowOpen.Equal(wantWin) {
		t.Errorf("extra WindowOpen = %v, want %v", extra.WindowOpen, wantWin)
	}
}

// TestNextOptions_DisabledOverride_BooksNeither: a disabled-date override
// must suppress the extra as well as the primary (pause semantics).
func TestNextOptions_DisabledOverride_BooksNeither(t *testing.T) {
	loc := mustLoc(t)
	cfg := extrasScheduleCfg(t)
	cfg.OneTimeOverrides = config.OneTimeOverrides{
		"2026-04-28": {Enabled: false},
	}
	from := time.Date(2026, 4, 27, 12, 0, 0, 0, loc)
	opts, err := NextOptions(cfg, from, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := tuesdayOpts(opts, 28); len(got) != 0 {
		t.Fatalf("disabled override should yield no Tuesday options at all, got %+v", got)
	}
	// The next Tuesday is untouched: primary + extra both present.
	if got := tuesdayOpts(opts, 5); len(got) != 2 {
		t.Fatalf("following Tuesday should keep primary+extra, got %+v", got)
	}
}

// TestNextOptions_ExplicitOverride_SuppressesExtra: an override that
// redefines the day's primary without re-declaring extras must not emit
// the weekday extra for that date.
func TestNextOptions_ExplicitOverride_SuppressesExtra(t *testing.T) {
	loc := mustLoc(t)
	cfg := extrasScheduleCfg(t)
	cfg.OneTimeOverrides = config.OneTimeOverrides{
		"2026-04-28": {
			Enabled: true,
			Options: []config.ClassOption{{Time: "10:00", Category: "Hall A"}},
		},
	}
	from := time.Date(2026, 4, 27, 12, 0, 0, 0, loc)
	opts, err := NextOptions(cfg, from, 3)
	if err != nil {
		t.Fatal(err)
	}
	tue := tuesdayOpts(opts, 28)
	if len(tue) != 1 || tue[0].Extra || tue[0].Time != "10:00" {
		t.Fatalf("want only the override primary 10:00, got %+v", tue)
	}
}
