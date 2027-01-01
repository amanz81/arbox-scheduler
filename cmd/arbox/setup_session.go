package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"arbox-scheduler/internal/config"
	"gopkg.in/yaml.v3"
)

// Save modes for a setup day. Every tap in /setup auto-saves immediately in
// the day's current mode; the mode buttons switch the mode (and move the
// day's saved entry between the two files).
const (
	setupModePersistent = "persistent" // user_plan.yaml — every future week
	setupModeOnce       = "once"       // one_time_overrides.yaml — next occurrence only
)

// setupSession is persisted JSON while the user is toggling inline buttons.
type setupSession struct {
	Version    int                            `json:"v"`
	Candidates map[string][]setupCandidate    `json:"candidates"`
	// Dates: weekday key -> ISO date of the occurrence whose classes are in
	// Candidates[key]. Usually the next occurrence; when that day has no
	// published classes (box closed / not yet published) the candidates come
	// from the following occurrence, and Dates records which one — date
	// labels and one-time overrides must target the displayed date.
	Dates map[string]string `json:"dates,omitempty"`
	Picks      map[string][]int               `json:"picks"` // weekday key -> indices into Candidates[key]; [0] is the day's primary, the rest are extras (additional same-day bookings)
	// Modes: weekday key -> setupMode*. Absent means persistent.
	Modes map[string]string `json:"modes,omitempty"`
	// PlanSnapshot: weekday key -> the user_plan.yaml overlay value when the
	// session started (nil pointer = day absent from the overlay). Used to
	// undo a persistent auto-save when the day is switched to one-time.
	PlanSnapshot map[string]*config.DayConfig `json:"plan_snapshot,omitempty"`
	// OverrideSnapshot: ISO date -> the one_time_overrides.yaml value when
	// the session started (nil pointer = no override for that date). Used to
	// undo a one-time auto-save when the day is switched to persistent.
	OverrideSnapshot map[string]*config.DayConfig `json:"override_snapshot,omitempty"`
}

// dayMode returns the day's current save mode (default persistent).
func (s *setupSession) dayMode(dayKey string) string {
	if s != nil && s.Modes != nil && s.Modes[dayKey] == setupModeOnce {
		return setupModeOnce
	}
	return setupModePersistent
}

func (s *setupSession) setDayMode(dayKey, mode string) {
	if s.Modes == nil {
		s.Modes = map[string]string{}
	}
	s.Modes[dayKey] = mode
}

// snapshotSetupState records the pre-session overlay/override values for
// every candidate weekday (and its next-occurrence date) so a later mode
// switch can restore the scope the day is being moved away from. Missing
// files simply yield nil snapshots (= "nothing was there").
func snapshotSetupState(cfg *config.Config, sess *setupSession) {
	sess.PlanSnapshot = map[string]*config.DayConfig{}
	sess.OverrideSnapshot = map[string]*config.DayConfig{}

	var planWrap struct {
		Days map[string]config.DayConfig `yaml:"days"`
	}
	if raw, err := os.ReadFile(userPlanOverlayPath()); err == nil {
		_ = yaml.Unmarshal(raw, &planWrap)
	}
	var ovWrap struct {
		Overrides map[string]config.DayConfig `yaml:"overrides"`
	}
	if raw, err := os.ReadFile(oneTimeOverridesPath()); err == nil {
		_ = yaml.Unmarshal(raw, &ovWrap)
	}

	loc := cfg.Location()
	for dayKey := range sess.Candidates {
		if v, ok := planWrap.Days[dayKey]; ok {
			vv := v
			sess.PlanSnapshot[dayKey] = &vv
		} else {
			sess.PlanSnapshot[dayKey] = nil
		}
		if date := sessionDateForDay(sess, dayKey, loc); date != "" {
			if v, ok := ovWrap.Overrides[date]; ok {
				vv := v
				sess.OverrideSnapshot[date] = &vv
			} else {
				sess.OverrideSnapshot[date] = nil
			}
		}
	}
}

func readSetupSession() (*setupSession, error) {
	path := setupSessionPath()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var s setupSession
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	if s.Picks == nil {
		s.Picks = map[string][]int{}
	}
	return &s, nil
}

func writeSetupSession(s *setupSession) error {
	path := setupSessionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func deleteSetupSession() error {
	err := os.Remove(setupSessionPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// seedSetupPicksFromConfig maps the current merged config onto setup
// candidates (same weekday, time, category substring) so /setup opens with
// the user's saved plan visibly selected. The day's primary comes first,
// then its extras (config.ExtrasFor) — both are seeded so a saved extra
// (e.g. Tuesday Yoga) shows as marked, not as an unselected candidate the
// user could accidentally replace.
func seedSetupPicksFromConfig(cfg *config.Config, cands map[string][]setupCandidate) map[string][]int {
	picks := make(map[string][]int)
	for dayKey, row := range cands {
		wd, ok := dayKeyToWeekday[dayKey]
		if !ok {
			continue
		}
		wanted := append([]config.ClassOption{}, cfg.OptionsFor(wd)...)
		wanted = append(wanted, cfg.ExtrasFor(wd)...)
		if len(wanted) == 0 {
			continue
		}
		seenIdx := make(map[int]bool)
		for _, co := range wanted {
			for i, c := range row {
				if seenIdx[i] {
					continue
				}
				if c.Time != co.Time {
					continue
				}
				coCat := strings.TrimSpace(co.Category)
				if coCat != "" && !strings.Contains(strings.ToLower(c.Category), strings.ToLower(coCat)) {
					continue
				}
				picks[dayKey] = append(picks[dayKey], i)
				seenIdx[i] = true
				break
			}
		}
	}
	return picks
}

// togglePick manages a day's marks: picks[0] is the day's PRIMARY class,
// picks[1:] are EXTRAS — additional classes booked the same day (stored as
// extra_options, never as a replacement of the primary). Semantics:
//   - tap an unmarked candidate with no picks yet → becomes the primary
//   - tap an unmarked candidate when a primary exists → appended as an extra
//   - tap a marked EXTRA → removes only that extra
//   - tap the marked PRIMARY → clears the whole day (extras hang off the
//     primary; this matches the old radio behavior of clearing the day's
//     only mark, extended to everything the mark carried)
//
// (This replaces the old radio behavior, where a second tap REPLACED the
// first pick — which made it impossible to mark e.g. Weightlifting + Yoga
// on the same Tuesday.)
//
// Returns a short human action label for the Telegram callback ack.
func togglePick(s *setupSession, dayKey string, idx int) string {
	if s.Picks == nil {
		s.Picks = map[string][]int{}
	}
	cur := s.Picks[dayKey]
	for pos, p := range cur {
		if p != idx {
			continue
		}
		if pos == 0 {
			s.Picks[dayKey] = nil
			return "cleared (rest day)"
		}
		out := make([]int, 0, len(cur)-1)
		out = append(out, cur[:pos]...)
		out = append(out, cur[pos+1:]...)
		s.Picks[dayKey] = out
		return "extra removed"
	}
	if len(cur) == 0 {
		s.Picks[dayKey] = []int{idx}
		return "selected"
	}
	out := append([]int(nil), cur...)
	s.Picks[dayKey] = append(out, idx)
	return "added as extra"
}

// writeUserPlanFromSession builds user_plan.yaml from picks + candidates and
// validates the merged config before writing.
func writeUserPlanFromSession(cfgPath string, s *setupSession) error {
	if s == nil || len(s.Candidates) == 0 {
		return fmt.Errorf("no setup session; run /setup first")
	}
	merged, err := buildDayMapFromSession(s)
	if err != nil {
		return err
	}
	c2, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	for k, v := range merged {
		c2.Days[k] = v
	}
	if err := c2.Validate(); err != nil {
		return fmt.Errorf("merged config invalid: %w", err)
	}

	out := struct {
		Days map[string]config.DayConfig `yaml:"days"`
	}{Days: merged}
	raw, err := yaml.Marshal(&out)
	if err != nil {
		return err
	}
	path := userPlanOverlayPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return deleteSetupSession()
}

// buildDayMapFromSession returns only weekdays that appeared in the setup
// session. For each: if user picked ≥1 slot → enabled, with picks[0] as the
// primary option and picks[1:] as extra_options; if candidates existed but
// picks empty → explicit rest day (disabled).
func buildDayMapFromSession(s *setupSession) (map[string]config.DayConfig, error) {
	out := make(map[string]config.DayConfig)
	for dayKey, cands := range s.Candidates {
		dayKey = strings.ToLower(dayKey)
		picks := s.Picks[dayKey]
		if len(cands) == 0 {
			continue
		}
		if len(picks) == 0 {
			out[dayKey] = config.DayConfig{Enabled: false}
			continue
		}
		seen := make(map[int]bool)
		var opts []config.ClassOption
		for _, idx := range picks {
			if idx < 0 || idx >= len(cands) {
				return nil, fmt.Errorf("%s: invalid pick index %d", dayKey, idx)
			}
			if seen[idx] {
				continue
			}
			seen[idx] = true
			c := cands[idx]
			opts = append(opts, config.ClassOption{Time: c.Time, Category: c.Category})
		}
		// picks[0] is the day's primary; picks[1:] are its extras.
		dc := config.DayConfig{Enabled: true, Options: opts[:1]}
		dc.ExtraOptions = mergeInvisibleExtras(s, dayKey, opts[1:])
		out[dayKey] = dc
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("nothing to save")
	}
	return out, nil
}

// summarizePicks returns a short human-readable summary of current picks.
func summarizePicks(s *setupSession) string {
	var lines []string
	for _, dayKey := range setupWeekdayOrder {
		picks, ok := s.Picks[dayKey]
		if !ok || len(picks) == 0 {
			continue
		}
		cands := s.Candidates[dayKey]
		var parts []string
		for i, idx := range picks {
			if idx >= 0 && idx < len(cands) {
				part := fmt.Sprintf("%s %s", cands[idx].Time, truncateRunes(cands[idx].Category, 24))
				if i > 0 {
					part += " (extra)" // additional same-day booking
				}
				parts = append(parts, part)
			}
		}
		if len(parts) > 0 {
			lines = append(lines, fmt.Sprintf("%s: %s", dayKey, strings.Join(parts, " + ")))
		}
	}
	if len(lines) == 0 {
		return "(no slots selected yet)"
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
