package config

import (
	"strings"
	"testing"
	"time"
)

// extrasCfg builds a validated config whose Tuesday carries a 09:00
// Weightlifting primary plus a 21:00 Yoga extra — the production shape
// this feature was built for.
func extrasCfg(t *testing.T) *Config {
	t.Helper()
	c := &Config{
		Timezone: "Asia/Jerusalem",
		Days: map[string]DayConfig{
			"tuesday": {
				Enabled:      true,
				Options:      []ClassOption{{Time: "09:00", Category: "Weightlifting Hall B"}},
				ExtraOptions: []ClassOption{{Time: "21:00", Category: "Yoga"}},
			},
		},
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("validate extras cfg: %v", err)
	}
	return c
}

func TestValidate_ExtraOptionsAreNotClamped(t *testing.T) {
	c := &Config{
		Timezone: "Asia/Jerusalem",
		Days: map[string]DayConfig{
			"tuesday": {
				Enabled: true,
				Options: []ClassOption{{Time: "09:00", Category: "Weightlifting"}},
				ExtraOptions: []ClassOption{
					{Time: "21:00", Category: "Yoga"},
					{Time: "19:00", Category: "Gymnastics"},
				},
			},
		},
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	extras := c.ExtrasFor(time.Tuesday)
	if len(extras) != 2 {
		t.Fatalf("extras must survive Validate unclamped, got %d: %+v", len(extras), extras)
	}
	// The primary clamp must still hold at exactly one option.
	if opts := c.OptionsFor(time.Tuesday); len(opts) != 1 {
		t.Fatalf("primary should stay clamped to 1, got %+v", opts)
	}
}

func TestValidate_ExtraOptionsBadTimeFails(t *testing.T) {
	c := &Config{
		Timezone: "Asia/Jerusalem",
		Days: map[string]DayConfig{
			"tuesday": {
				Enabled:      true,
				Options:      []ClassOption{{Time: "09:00"}},
				ExtraOptions: []ClassOption{{Time: "9pm", Category: "Yoga"}},
			},
		},
	}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "extra_options[0]") {
		t.Fatalf("want extra_options validation error, got %v", err)
	}
}

func TestExtrasFor_DisabledOrMissingDay(t *testing.T) {
	c := extrasCfg(t)
	if got := c.ExtrasFor(time.Wednesday); got != nil {
		t.Errorf("missing day should yield nil extras, got %+v", got)
	}
	c.Days["tuesday"] = DayConfig{
		Enabled:      false,
		ExtraOptions: []ClassOption{{Time: "21:00", Category: "Yoga"}},
	}
	if got := c.ExtrasFor(time.Tuesday); got != nil {
		t.Errorf("disabled day should yield nil extras, got %+v", got)
	}
}

// tuesdayDate is 2026-04-28, a real Tuesday in Asia/Jerusalem.
func tuesdayDate(c *Config) time.Time {
	return time.Date(2026, 4, 28, 12, 0, 0, 0, c.Location())
}

func TestExtrasForDate_NoOverride_WeekdayExtras(t *testing.T) {
	c := extrasCfg(t)
	extras := c.ExtrasForDate(tuesdayDate(c))
	if len(extras) != 1 || extras[0].Time != "21:00" || extras[0].Category != "Yoga" {
		t.Fatalf("want [21:00 Yoga], got %+v", extras)
	}
}

func TestExtrasForDate_DisabledOverride_KillsExtras(t *testing.T) {
	c := extrasCfg(t)
	c.OneTimeOverrides = OneTimeOverrides{
		"2026-04-28": {Enabled: false},
	}
	if got := c.ExtrasForDate(tuesdayDate(c)); got != nil {
		t.Fatalf("disabled override must kill extras too, got %+v", got)
	}
}

func TestExtrasForDate_ExplicitOverride_SuppressesWeekdayExtras(t *testing.T) {
	c := extrasCfg(t)
	c.OneTimeOverrides = OneTimeOverrides{
		"2026-04-28": {
			Enabled: true,
			Options: []ClassOption{{Time: "10:00", Category: "Hall A"}},
		},
	}
	if got := c.ExtrasForDate(tuesdayDate(c)); got != nil {
		t.Fatalf("explicit override without extras must suppress weekday extras, got %+v", got)
	}
}

func TestExtrasForDate_ExplicitOverride_WithOwnExtras(t *testing.T) {
	c := extrasCfg(t)
	c.OneTimeOverrides = OneTimeOverrides{
		"2026-04-28": {
			Enabled:      true,
			Options:      []ClassOption{{Time: "10:00", Category: "Hall A"}},
			ExtraOptions: []ClassOption{{Time: "20:00", Category: "Pilates"}},
		},
	}
	got := c.ExtrasForDate(tuesdayDate(c))
	if len(got) != 1 || got[0].Time != "20:00" || got[0].Category != "Pilates" {
		t.Fatalf("want override's own [20:00 Pilates], got %+v", got)
	}
}

func TestExtrasForDate_EnabledOnlyOverride_FallsBackToWeekday(t *testing.T) {
	c := extrasCfg(t)
	c.OneTimeOverrides = OneTimeOverrides{
		"2026-04-28": {Enabled: true},
	}
	got := c.ExtrasForDate(tuesdayDate(c))
	if len(got) != 1 || got[0].Category != "Yoga" {
		t.Fatalf("enabled-only override should keep weekday extras, got %+v", got)
	}
}
