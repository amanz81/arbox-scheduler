package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ClassOption is one class identity we'd accept booking for a given day.
// Days may list multiple options in priority order (index 0 = most preferred).
type ClassOption struct {
	Time     string `yaml:"time"`               // "HH:MM" in config TZ
	Category string `yaml:"category,omitempty"` // substring of Arbox box_categories.name; optional
}

// DayConfig describes what we want to book on a given weekday.
//
// Two ways to write it:
//   - Shorthand: `time: "08:30"` (optionally `category:`) — a single option.
//   - Full:      `options: [{time: "08:30", category: "Hall B"}, ...]` —
//                ordered list, first entry is the preferred class.
//
// A day is "actionable" only if Enabled=true AND has at least one resolvable
// option (via shorthand, options list, or the config-level default_time).
type DayConfig struct {
	Enabled bool `yaml:"enabled"`

	// Shorthand for a single-option day. Mutually exclusive with Options.
	Time     string `yaml:"time,omitempty"`
	Category string `yaml:"category,omitempty"`

	// Full form: ordered priority list. Index 0 is highest priority.
	Options []ClassOption `yaml:"options,omitempty"`

	// ExtraOptions are ADDITIONAL classes booked on the same day, on top of
	// the primary option above — e.g. Tuesday 09:00 Weightlifting (primary)
	// plus Tuesday 21:00 Yoga (extra). Unlike Options they are NOT a
	// priority list: every entry is booked, each at its own time. They are
	// validated separately and never pass through the options[0] clamp in
	// Validate. Resolution for a concrete date lives in ExtrasForDate
	// (overrides.go); the weekday-level accessor is ExtrasFor.
	ExtraOptions []ClassOption `yaml:"extra_options,omitempty"`
}

// CategoryFilter is the global include/exclude used when an option doesn't
// specify its own `category`. Substring match, case-insensitive.
type CategoryFilter struct {
	Include []string `yaml:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty"`
}

// UnmarshalYAML accepts either a YAML sequence of strings or a single
// flow-style string like `Hall A, Hall B` (common copy-paste mistake).
func (cf *CategoryFilter) UnmarshalYAML(n *yaml.Node) error {
	*cf = CategoryFilter{}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn := n.Content[i]
		vn := n.Content[i+1]
		if kn.Kind != yaml.ScalarNode {
			continue
		}
		switch kn.Value {
		case "include":
			cf.Include = flattenYAMLStringList(vn)
		case "exclude":
			cf.Exclude = flattenYAMLStringList(vn)
		}
	}
	return nil
}

func flattenYAMLStringList(node *yaml.Node) []string {
	if node == nil || node.Kind == 0 {
		return nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		s := strings.TrimSpace(node.Value)
		if s == "" {
			return nil
		}
		if !strings.Contains(s, ",") {
			return []string{s}
		}
		var out []string
		for _, p := range strings.Split(s, ",") {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		return out
	case yaml.SequenceNode:
		var out []string
		for _, c := range node.Content {
			if c.Kind == yaml.ScalarNode {
				if t := strings.TrimSpace(c.Value); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	default:
		return nil
	}
}

type Config struct {
	Timezone       string               `yaml:"timezone"`
	DefaultTime    string               `yaml:"default_time,omitempty"`
	CategoryFilter CategoryFilter       `yaml:"category_filter,omitempty"`
	Days           map[string]DayConfig `yaml:"days"`

	// Gym is an optional case-insensitive substring used to pick the right
	// box+location when /api/v2/boxes/locations returns more than one (e.g.
	// member of multiple gyms). Matched against box name and location name.
	Gym string `yaml:"gym,omitempty"`

	// OneTimeOverrides is populated from one_time_overrides.yaml (a separate
	// file from user_plan.yaml). Map key is YYYY-MM-DD; the DayConfig applies
	// ONLY to that date and takes precedence over Days[weekday]. Written by
	// Telegram's per-day "Just Sun 26 Apr" save button; read by the scheduler
	// via OptionsForDate. See overrides.go.
	OneTimeOverrides OneTimeOverrides `yaml:"-"`

	loc *time.Location
}

var validDays = []string{
	"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday",
}

var hhmmRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// Load reads and parses a YAML config file. Call Validate() for semantic checks.
//
// Environment overrides (applied AFTER YAML parse, so they win):
//   ARBOX_GYM       — overrides `gym:` (substring match for multi-gym accounts)
//   ARBOX_TIMEZONE  — overrides `timezone:` (e.g. "Europe/Berlin")
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if env := strings.TrimSpace(os.Getenv("ARBOX_GYM")); env != "" {
		c.Gym = env
	}
	if env := strings.TrimSpace(os.Getenv("ARBOX_TIMEZONE")); env != "" {
		c.Timezone = env
	}
	return &c, nil
}

// Validate performs semantic checks: known day keys, valid HH:MM times, TZ
// resolvable, and that every enabled day resolves to at least one option.
func (c *Config) Validate() error {
	var errs []string

	if strings.TrimSpace(c.Timezone) == "" {
		errs = append(errs, "timezone is required")
	} else {
		loc, err := time.LoadLocation(c.Timezone)
		if err != nil {
			errs = append(errs, fmt.Sprintf("invalid timezone %q: %v", c.Timezone, err))
		} else {
			c.loc = loc
		}
	}

	if c.DefaultTime != "" && !hhmmRe.MatchString(c.DefaultTime) {
		errs = append(errs, fmt.Sprintf("default_time %q is not HH:MM", c.DefaultTime))
	}

	known := map[string]bool{}
	for _, d := range validDays {
		known[d] = true
	}
	for key := range c.Days {
		if !known[strings.ToLower(key)] {
			errs = append(errs, fmt.Sprintf("unknown day key %q", key))
		}
	}

	for _, day := range validDays {
		d, ok := c.Days[day]
		if !ok {
			continue
		}
		if d.Time != "" && len(d.Options) > 0 {
			errs = append(errs, fmt.Sprintf("%s: set either `time:` OR `options:`, not both", day))
			continue
		}
		if d.Time != "" && !hhmmRe.MatchString(d.Time) {
			errs = append(errs, fmt.Sprintf("%s: time %q is not HH:MM", day, d.Time))
		}
		for i, opt := range d.Options {
			if opt.Time == "" {
				errs = append(errs, fmt.Sprintf("%s: options[%d] is missing time", day, i))
			} else if !hhmmRe.MatchString(opt.Time) {
				errs = append(errs, fmt.Sprintf("%s: options[%d].time %q is not HH:MM", day, i, opt.Time))
			}
		}
		// ExtraOptions are validated on their own and are NEVER clamped:
		// unlike Options (a priority list where only [0] survives), every
		// extra is a real additional booking for the same day.
		for i, opt := range d.ExtraOptions {
			if opt.Time == "" {
				errs = append(errs, fmt.Sprintf("%s: extra_options[%d] is missing time", day, i))
			} else if !hhmmRe.MatchString(opt.Time) {
				errs = append(errs, fmt.Sprintf("%s: extra_options[%d].time %q is not HH:MM", day, i, opt.Time))
			}
		}
		// Priority-list fallback was removed on purpose (see PR notes: a
		// waitlist entry on the fallback class PLUS a BOOKED spot on the
		// preferred class was confusing, and the new per-date overrides
		// file covers "just this time, book X instead"). If legacy YAML
		// still ships multiple options we clamp to the first and log it —
		// validate surfaces the drop so the user notices + can remove
		// dead entries from their file.
		if len(d.Options) > 1 {
			dropped := d.Options[1:]
			dropList := make([]string, 0, len(dropped))
			for _, o := range dropped {
				dropList = append(dropList, fmt.Sprintf("%s/%s", o.Time, o.Category))
			}
			fmt.Fprintf(os.Stderr,
				"[config] %s: priority fallback is no longer supported; keeping only options[0]=%s/%s, dropping %d fallback(s): %s\n",
				day, d.Options[0].Time, d.Options[0].Category, len(dropped), strings.Join(dropList, ", "))
			d.Options = d.Options[:1]
			c.Days[day] = d
		}
		if d.Enabled {
			if d.Time == "" && len(d.Options) == 0 && c.DefaultTime == "" {
				errs = append(errs,
					fmt.Sprintf("%s is enabled but has no time/options and no default_time is set", day))
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("config invalid:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// Location returns the parsed timezone. Validate must have succeeded.
func (c *Config) Location() *time.Location {
	if c.loc == nil {
		if loc, err := time.LoadLocation(c.Timezone); err == nil {
			c.loc = loc
		}
	}
	return c.loc
}

// OptionsFor returns the ClassOption for a day as a single-element slice, or
// nil if the day is disabled/missing/unresolvable.
//
// Priority-list fallback (multiple options per day) was removed: see
// Validate — any legacy multi-option YAML is clamped to options[0] with a
// stderr warning. The slice-of-one return shape is kept so callers that used
// to iterate options still compile; every call site now runs at most one
// iteration.
func (c *Config) OptionsFor(day time.Weekday) []ClassOption {
	key := strings.ToLower(day.String())
	d, ok := c.Days[key]
	if !ok || !d.Enabled {
		return nil
	}
	if len(d.Options) > 0 {
		// Clamp to the first entry (Validate should already have trimmed
		// this, but be defensive in case someone built a Config programmatically).
		return []ClassOption{d.Options[0]}
	}
	t := d.Time
	if t == "" {
		t = c.DefaultTime
	}
	if t == "" {
		return nil
	}
	return []ClassOption{{Time: t, Category: d.Category}}
}

// ExtrasFor returns the day's extra options (additional same-day bookings
// on top of the primary option — see DayConfig.ExtraOptions), or nil if the
// day is disabled/missing or declares no extras. Every entry is returned:
// extras are a booking list, not a priority list, so there is no clamp.
// The returned slice is a copy so callers can't mutate the config.
func (c *Config) ExtrasFor(day time.Weekday) []ClassOption {
	key := strings.ToLower(day.String())
	d, ok := c.Days[key]
	if !ok || !d.Enabled || len(d.ExtraOptions) == 0 {
		return nil
	}
	out := make([]ClassOption, len(d.ExtraOptions))
	copy(out, d.ExtraOptions)
	return out
}

// TimeFor is a compatibility shim for the old single-option API; it returns
// the top-priority option's time. Prefer OptionsFor for new code.
func (c *Config) TimeFor(day time.Weekday) (string, bool) {
	opts := c.OptionsFor(day)
	if len(opts) == 0 {
		return "", false
	}
	return opts[0].Time, true
}
