package main

// Two single-day save helpers used by the per-day inline keyboard buttons in
// /setup. They share the underlying picks → DayConfig building logic with
// handleSetupDone but commit only one weekday's entry — either to
// user_plan.yaml (persistent, every future {weekday}) or to
// one_time_overrides.yaml (one-time, this date only).
//
// These are separate from handleSetupDone because the "save one day" buttons
// are shortcuts for the common case where the user only wants to edit one
// weekday. /setupdone still commits the whole session across all days; use
// that for bulk edits.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"arbox-scheduler/internal/config"
)

// savePersistentForDay commits s.Picks[dayKey] to user_plan.yaml without
// touching other weekdays. Returns the pretty summary line for the chat
// reply. The caller is expected to have validated dayKey and picked indices.
//
// Behaviour (mirrors buildDayMapFromSession for one weekday):
//   - picks empty  → rest day for that weekday (enabled:false in the overlay)
//   - picks non-nil → enabled:true + Options in tap order
//
// We load + rewrite the overlay in place (preserving other weekdays' entries)
// so this doesn't step on another save. File is 0o600, atomic rename.
func savePersistentForDay(cfgPath, dayKey string, s *setupSession) (string, error) {
	dayKey = strings.ToLower(strings.TrimSpace(dayKey))
	if _, ok := dayKeyToWeekday[dayKey]; !ok {
		return "", fmt.Errorf("unknown weekday %q", dayKey)
	}
	if s == nil || len(s.Candidates[dayKey]) == 0 {
		return "", fmt.Errorf("no candidates for %s in this setup session", dayKey)
	}

	newDay, err := buildDayConfigForKey(s, dayKey)
	if err != nil {
		return "", err
	}

	// Load existing overlay so we keep other weekdays' entries.
	overlayPath := userPlanOverlayPath()
	var wrap struct {
		Days map[string]config.DayConfig `yaml:"days"`
	}
	if existing, err := os.ReadFile(overlayPath); err == nil {
		_ = yaml.Unmarshal(existing, &wrap)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read overlay: %w", err)
	}
	if wrap.Days == nil {
		wrap.Days = map[string]config.DayConfig{}
	}
	wrap.Days[dayKey] = newDay

	// Validate the full merged result (base + overlay) before writing so a
	// broken YAML can't sneak in.
	c2, err := config.Load(cfgPath)
	if err != nil {
		return "", err
	}
	for k, v := range wrap.Days {
		c2.Days[k] = v
	}
	if err := c2.Validate(); err != nil {
		return "", fmt.Errorf("merged config invalid: %w", err)
	}

	if err := writeYAMLAtomic(overlayPath, wrap); err != nil {
		return "", err
	}
	return prettySummaryForOneDay(newDay, dayKey), nil
}

// saveOneTimeForDay commits a single DayConfig to one_time_overrides.yaml for
// the next occurrence of `dayKey` in the config's timezone. Returns the
// pretty summary line for the chat reply, and the ISO date ("2026-04-26") it
// attached the override to.
func saveOneTimeForDay(cfgPath, dayKey string, s *setupSession) (string, string, error) {
	dayKey = strings.ToLower(strings.TrimSpace(dayKey))
	if _, ok := dayKeyToWeekday[dayKey]; !ok {
		return "", "", fmt.Errorf("unknown weekday %q", dayKey)
	}
	if s == nil || len(s.Candidates[dayKey]) == 0 {
		return "", "", fmt.Errorf("no candidates for %s in this setup session", dayKey)
	}

	newDay, err := buildDayConfigForKey(s, dayKey)
	if err != nil {
		return "", "", err
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		return "", "", err
	}
	if err := cfg.Validate(); err != nil {
		return "", "", err
	}
	loc := cfg.Location()
	targetDate := sessionDateForDay(s, dayKey, loc)
	if targetDate == "" {
		return "", "", fmt.Errorf("could not compute next %s date", dayKey)
	}

	// Read existing overrides file, merge our new entry, drop expired
	// entries, write back.
	overridesPath := oneTimeOverridesPath()
	type overridesFile struct {
		Version   int                         `yaml:"version"`
		Overrides map[string]config.DayConfig `yaml:"overrides"`
	}
	var wrap overridesFile
	if existing, err := os.ReadFile(overridesPath); err == nil {
		_ = yaml.Unmarshal(existing, &wrap)
	} else if !os.IsNotExist(err) {
		return "", "", fmt.Errorf("read overrides: %w", err)
	}
	if wrap.Overrides == nil {
		wrap.Overrides = map[string]config.DayConfig{}
	}
	wrap.Version = 1
	today := time.Now().In(loc).Format("2006-01-02")
	for k := range wrap.Overrides {
		if k < today {
			delete(wrap.Overrides, k)
		}
	}
	wrap.Overrides[targetDate] = newDay

	if err := writeYAMLAtomic(overridesPath, wrap); err != nil {
		return "", "", err
	}
	return prettySummaryForOneDay(newDay, dayKey), targetDate, nil
}

// buildDayConfigForKey produces the same DayConfig shape buildDayMapFromSession
// would produce for a single weekday key. Extracted so both persistent and
// one-time saves share the picks→DayConfig rules.
func buildDayConfigForKey(s *setupSession, dayKey string) (config.DayConfig, error) {
	cands := s.Candidates[dayKey]
	picks := s.Picks[dayKey]
	if len(picks) == 0 {
		return config.DayConfig{Enabled: false}, nil
	}
	seen := make(map[int]bool)
	var opts []config.ClassOption
	for _, idx := range picks {
		if idx < 0 || idx >= len(cands) {
			return config.DayConfig{}, fmt.Errorf("%s: invalid pick index %d", dayKey, idx)
		}
		if seen[idx] {
			continue
		}
		seen[idx] = true
		c := cands[idx]
		opts = append(opts, config.ClassOption{Time: c.Time, Category: c.Category})
	}
	// picks[0] is the day's primary; picks[1:] are extras — additional
	// same-day bookings stored as extra_options, never as a replacement
	// of (or priority list under) the primary.
	dc := config.DayConfig{Enabled: true, Options: opts[:1]}
	dc.ExtraOptions = mergeInvisibleExtras(s, dayKey, opts[1:])
	return dc, nil
}

// mergeInvisibleExtras appends pre-session extras (from the plan snapshot)
// that no candidate in the day's setup list represents. Picks carry the
// day's extras, but a saved extra whose class isn't among this session's
// candidates (e.g. the gym didn't publish that class inside the setup
// horizon) was never seeded into picks and had no button to unmark —
// dropping it on save would be silent data loss. An extra that DOES match
// a candidate is governed by picks alone: not picked means unmarked.
func mergeInvisibleExtras(s *setupSession, dayKey string, extras []config.ClassOption) []config.ClassOption {
	if s == nil {
		return extras
	}
	snap := s.PlanSnapshot[dayKey]
	if snap == nil || len(snap.ExtraOptions) == 0 {
		return extras
	}
	cands := s.Candidates[dayKey]
	for _, e := range snap.ExtraOptions {
		visible := false
		for _, c := range cands {
			if c.Time != e.Time {
				continue
			}
			ec := strings.TrimSpace(e.Category)
			if ec == "" || strings.Contains(strings.ToLower(c.Category), strings.ToLower(ec)) {
				visible = true
				break
			}
		}
		if !visible {
			extras = append(extras, e)
		}
	}
	return extras
}

// nextDateForDayKey returns the ISO date of the next occurrence of dayKey in
// loc. Today counts as "today" — so if dayKey is Sunday and it's currently
// Sunday afternoon in loc, the returned date is today, NOT next Sunday. The
// user's intent for "Just this Sunday" is the imminent one; the booking
// window check that guards against already-past class_starts lives in
// NextOptions, not here.
// sessionDateForDay returns the ISO date a one-time override for dayKey
// belongs to in the context of a setup session: the occurrence whose classes
// the session displays (which may be the following occurrence when the
// nearest one has no published classes). Sessions without a recorded date
// fall back to the plain next occurrence.
func sessionDateForDay(s *setupSession, dayKey string, loc *time.Location) string {
	if s != nil && s.Dates != nil {
		if d := s.Dates[dayKey]; d != "" {
			return d
		}
	}
	return nextDateForDayKey(dayKey, loc)
}

func nextDateForDayKey(dayKey string, loc *time.Location) string {
	wd, ok := dayKeyToWeekday[strings.ToLower(dayKey)]
	if !ok {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	now := time.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	for i := 0; i < 14; i++ {
		d := start.AddDate(0, 0, i)
		if d.Weekday() == wd {
			return d.Format("2006-01-02")
		}
	}
	return ""
}

// prettySummaryForOneDay makes a one-line human summary like "08:00 Hall B →
// 08:00 Hall A" or "rest day".
func prettySummaryForOneDay(d config.DayConfig, dayKey string) string {
	if !d.Enabled {
		return fmt.Sprintf("%s: rest day", dayKey)
	}
	var parts []string
	if len(d.Options) > 0 {
		for _, o := range d.Options {
			parts = append(parts, fmt.Sprintf("%s %s", o.Time, truncateRunes(strings.TrimSpace(o.Category), 24)))
		}
	} else if d.Time != "" {
		parts = append(parts, fmt.Sprintf("%s %s", d.Time, truncateRunes(strings.TrimSpace(d.Category), 24)))
	}
	for _, e := range d.ExtraOptions {
		parts = append(parts, fmt.Sprintf("%s %s (extra)", e.Time, truncateRunes(strings.TrimSpace(e.Category), 24)))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s: (no options)", dayKey)
	}
	return fmt.Sprintf("%s: %s", dayKey, strings.Join(parts, " + "))
}

// applyPlanDay sets (val != nil) or removes (val == nil) one weekday's entry
// in the user_plan.yaml overlay, preserving other weekdays. When setting, the
// merged config is validated before writing, mirroring savePersistentForDay.
func applyPlanDay(cfgPath, dayKey string, val *config.DayConfig) error {
	overlayPath := userPlanOverlayPath()
	var wrap struct {
		Days map[string]config.DayConfig `yaml:"days"`
	}
	if existing, err := os.ReadFile(overlayPath); err == nil {
		_ = yaml.Unmarshal(existing, &wrap)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read overlay: %w", err)
	}
	if wrap.Days == nil {
		wrap.Days = map[string]config.DayConfig{}
	}
	if val == nil {
		delete(wrap.Days, dayKey)
	} else {
		wrap.Days[dayKey] = *val
		c2, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		for k, v := range wrap.Days {
			c2.Days[k] = v
		}
		if err := c2.Validate(); err != nil {
			return fmt.Errorf("merged config invalid: %w", err)
		}
	}
	return writeYAMLAtomic(overlayPath, wrap)
}

// applyOverrideForDay sets (val != nil) or removes (val == nil) the override
// for the session's occurrence of dayKey, pruning expired entries like
// saveOneTimeForDay does. Returns the ISO date the entry belongs to.
func applyOverrideForDay(cfgPath, dayKey string, val *config.DayConfig, s *setupSession) (string, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return "", err
	}
	loc := cfg.Location()
	targetDate := sessionDateForDay(s, dayKey, loc)
	if targetDate == "" {
		return "", fmt.Errorf("could not compute next %s date", dayKey)
	}
	overridesPath := oneTimeOverridesPath()
	type overridesFile struct {
		Version   int                         `yaml:"version"`
		Overrides map[string]config.DayConfig `yaml:"overrides"`
	}
	var wrap overridesFile
	if existing, err := os.ReadFile(overridesPath); err == nil {
		_ = yaml.Unmarshal(existing, &wrap)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read overrides: %w", err)
	}
	if wrap.Overrides == nil {
		wrap.Overrides = map[string]config.DayConfig{}
	}
	wrap.Version = 1
	today := time.Now().In(loc).Format("2006-01-02")
	for k := range wrap.Overrides {
		if k < today {
			delete(wrap.Overrides, k)
		}
	}
	if val == nil {
		delete(wrap.Overrides, targetDate)
	} else {
		wrap.Overrides[targetDate] = *val
	}
	if err := writeYAMLAtomic(overridesPath, wrap); err != nil {
		return "", err
	}
	return targetDate, nil
}

// autoSaveDay commits the day's current picks to the file matching its
// current mode. Returns the one-line summary and, in once mode, the ISO date
// the override landed on.
func autoSaveDay(cfgPath, dayKey string, s *setupSession) (string, string, error) {
	if s.dayMode(dayKey) == setupModeOnce {
		return saveOneTimeForDay(cfgPath, dayKey, s)
	}
	summary, err := savePersistentForDay(cfgPath, dayKey, s)
	return summary, "", err
}

// switchDayMode moves a day's saved entry between scopes: it restores the
// scope being left from the session snapshot (undoing this session's
// auto-saves there), switches the mode, then saves the current picks in the
// new scope. Switching to the already-active mode just re-saves.
func switchDayMode(cfgPath, dayKey, newMode string, s *setupSession) (string, string, error) {
	if s.dayMode(dayKey) == newMode {
		return autoSaveDay(cfgPath, dayKey, s)
	}
	if newMode == setupModeOnce {
		// Leaving persistent: put user_plan.yaml back to its session-start
		// value for this weekday, then save as a one-time override.
		if err := applyPlanDay(cfgPath, dayKey, s.PlanSnapshot[dayKey]); err != nil {
			return "", "", err
		}
		s.setDayMode(dayKey, setupModeOnce)
		return saveOneTimeForDay(cfgPath, dayKey, s)
	}
	// Leaving once: restore the override for the next occurrence to its
	// session-start value (usually: remove the one this session wrote),
	// then save to the recurring plan.
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return "", "", err
	}
	date := sessionDateForDay(s, dayKey, cfg.Location())
	if _, err := applyOverrideForDay(cfgPath, dayKey, s.OverrideSnapshot[date], s); err != nil {
		return "", "", err
	}
	s.setDayMode(dayKey, setupModePersistent)
	summary, err := savePersistentForDay(cfgPath, dayKey, s)
	return summary, "", err
}

// removeOneTimeForDay deletes the one-time override for the next occurrence
// of dayKey — the "changed my mind" path: the weekly plan governs that date
// again. The session forgets the override too (its snapshot is cleared, so a
// later mode switch cannot resurrect it) and the day returns to persistent
// mode, since the plan is once again what applies. Returns the ISO date the
// removed entry belonged to.
func removeOneTimeForDay(cfgPath, dayKey string, s *setupSession) (string, error) {
	isoDate, err := applyOverrideForDay(cfgPath, dayKey, nil, s)
	if err != nil {
		return "", err
	}
	if s != nil {
		if s.OverrideSnapshot != nil {
			s.OverrideSnapshot[isoDate] = nil
		}
		s.setDayMode(dayKey, setupModePersistent)
	}
	return isoDate, nil
}

// writeYAMLAtomic marshals v and writes to path via tmp + rename, 0o600. Keeps
// parent dir creation local so callers don't have to repeat it.
func writeYAMLAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

