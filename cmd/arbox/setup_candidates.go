package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"arbox-scheduler/internal/arboxapi"
	"arbox-scheduler/internal/config"
)

// setupCandidate is one selectable row in Telegram /setup (one Arbox class
// pattern: time + full category name for YAML substring matching).
type setupCandidate struct {
	Time     string `json:"time"`
	Category string `json:"category"`
	Label    string `json:"label"`
}

var setupWeekdayOrder = []string{
	"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday",
}

var dayKeyToWeekday = map[string]time.Weekday{
	"sunday":    time.Sunday,
	"monday":    time.Monday,
	"tuesday":   time.Tuesday,
	"wednesday": time.Wednesday,
	"thursday":  time.Thursday,
	"friday":    time.Friday,
	"saturday":  time.Saturday,
}

// buildSetupCandidates walks the next `horizonDays` calendar days, and for
// each weekday name picks the first occurrence of that weekday that actually
// has classes: when the nearest occurrence is a day the box is closed or has
// not published yet (empty after filtering), it falls forward to the next
// occurrence of the same weekday inside the horizon, so /setup always shows
// a full week whenever the box offers that weekday at all. Loads real
// classes from Arbox, filters with the global category_filter, and de-dupes
// by time + category name. Also returns the chosen occurrence's ISO date per
// weekday, so labels and one-time overrides target the date on display.
func buildSetupCandidates(ctx context.Context, cfg *config.Config, client *arboxapi.Client, locID, horizonDays int) (map[string][]setupCandidate, map[string]string, error) {
	loc := cfg.Location()
	from := time.Now().In(loc)
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)

	out := make(map[string][]setupCandidate)
	dates := make(map[string]string)
	for _, dayKey := range setupWeekdayOrder {
		want, ok := dayKeyToWeekday[dayKey]
		if !ok {
			continue
		}
		for i := 0; i < horizonDays; i++ {
			target := start.AddDate(0, 0, i)
			if target.Weekday() != want {
				continue
			}

			ctx2, cancel := context.WithTimeout(ctx, 25*time.Second)
			classes, err := client.GetScheduleDay(ctx2, target, locID)
			cancel()
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", dayKey, err)
			}

			seen := make(map[string]bool)
			var row []setupCandidate
			for _, cl := range classes {
				name := cl.ResolvedCategoryName()
				if !classPassesGlobalFilter(name, cfg.CategoryFilter) {
					continue
				}
				key := cl.Time + "\t" + strings.ToLower(name)
				if seen[key] {
					continue
				}
				seen[key] = true
				// Strip the gym's noisy prefix so labels fit in narrow Telegram
				// buttons (e.g. "CrossFit- Hall A" -> "Hall A", "Crossfit Hall B"
				// -> "Hall B"). Shorter labels render fully on mobile.
				short := shortenCategoryForButton(name)
				row = append(row, setupCandidate{
					Time:     cl.Time,
					Category: name,
					Label:    fmt.Sprintf("%s %s", hhmm(cl.Time), truncateRunes(short, 28)),
				})
			}
			sort.Slice(row, func(i, j int) bool {
				if row[i].Time != row[j].Time {
					return row[i].Time < row[j].Time
				}
				return row[i].Category < row[j].Category
			})
			if len(row) > 0 {
				out[dayKey] = row
				dates[dayKey] = target.Format("2006-01-02")
				break
			}
			// Empty occurrence (box closed / unpublished): fall forward to
			// the next occurrence of this weekday inside the horizon.
		}
	}
	return out, dates, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// shortenCategoryForButton drops common gym prefixes ("CrossFit- ", "Crossfit ")
// so the button text leads with the meaningful part (e.g. "Hall A").
func shortenCategoryForButton(name string) string {
	s := strings.TrimSpace(name)
	low := strings.ToLower(s)
	for _, p := range []string{"crossfit- ", "crossfit-", "crossfit "} {
		if strings.HasPrefix(low, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return s
}
