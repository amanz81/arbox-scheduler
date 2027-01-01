package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"arbox-scheduler/internal/arboxapi"
	"arbox-scheduler/internal/config"
	"arbox-scheduler/internal/notify"
)

const setupHorizonDays = 14

func tgAnswerCallback(ctx context.Context, hc *http.Client, base, callbackID, text string) error {
	return tgPostJSON(ctx, hc, base+"/answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
		"show_alert":        false,
	})
}

func tgSendMessageWithKeyboard(ctx context.Context, hc *http.Client, base string, chatID int64, text string, replyTo int64, keyboard [][]map[string]string) error {
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "MarkdownV2",
		"disable_web_page_preview": true,
		"reply_markup": map[string]any{
			"inline_keyboard": keyboard,
		},
	}
	if replyTo > 0 {
		payload["reply_to_message_id"] = replyTo
	}
	return tgPostJSON(ctx, hc, base+"/sendMessage", payload)
}

// tgEditMessageTextWithKeyboard replaces a message's text AND its inline
// keyboard in one editMessageText call — used after a /setup toggle so the
// day's summary line under the buttons always matches the marks.
func tgEditMessageTextWithKeyboard(ctx context.Context, hc *http.Client, base string, chatID, messageID int64, text string, keyboard [][]map[string]string) error {
	payload := map[string]any{
		"chat_id":                  chatID,
		"message_id":               messageID,
		"text":                     text,
		"parse_mode":               "MarkdownV2",
		"disable_web_page_preview": true,
		"reply_markup": map[string]any{
			"inline_keyboard": keyboard,
		},
	}
	return tgPostJSON(ctx, hc, base+"/editMessageText", payload)
}

// handleTelegramSetup fetches real Arbox classes and sends one inline-keyboard
// message per weekday that has at least one candidate.
func totalCandidates(cands map[string][]setupCandidate) int {
	n := 0
	for _, row := range cands {
		n += len(row)
	}
	return n
}

func handleTelegramSetup(ctx context.Context, hc *http.Client, base string, chatID, replyTo int64, cfg *config.Config, client *arboxapi.Client, locID int) error {
	cands, candDates, err := buildSetupCandidates(ctx, cfg, client, locID, setupHorizonDays)
	if err != nil {
		return err
	}
	if totalCandidates(cands) == 0 {
		_ = deleteSetupSession()
		msg := "*Weekly setup*\n" + notify.EscapeMarkdownV2(
			"No classes matched your filters for the next two weeks of real Arbox schedules (per weekday). "+
				"Check category_filter in config and that the box has published classes, then try /setup again.")
		return tgSendMessage(ctx, hc, base, chatID, msg, replyTo)
	}
	sess := &setupSession{
		Version:    1,
		Candidates: cands,
		Dates:      candDates,
		Picks:      seedSetupPicksFromConfig(cfg, cands),
	}
	snapshotSetupState(cfg, sess)
	if err := writeSetupSession(sess); err != nil {
		return err
	}

	// Single legend at the top — applies to every day below.
	headLines := []string{
		"*Weekly setup*",
		"",
		notify.EscapeMarkdownV2("Buttons below are real Arbox classes for the next occurrence of each weekday."),
		"",
		notify.EscapeMarkdownV2("Legend:"),
		notify.EscapeMarkdownV2("  ✓  selected — saved; the daemon will book it"),
		notify.EscapeMarkdownV2("  ○  off — not booked (a day with no ✓ becomes a rest day)"),
		"",
		notify.EscapeMarkdownV2("A day can have more than one ✓: the first is the main class, any others are extras booked the same day (e.g. Yoga in the evening). Extras never replace the main class."),
		notify.EscapeMarkdownV2("Tap a ✓ again to remove it — removing an extra removes just it; removing the main class clears the whole day."),
		notify.EscapeMarkdownV2("The line under each day lists exactly what's saved; extras are marked (extra) there."),
		notify.EscapeMarkdownV2("Existing ✓ are seeded from your saved plan."),
		"",
		notify.EscapeMarkdownV2("Auto-save: every tap saves immediately — no separate save step."),
		notify.EscapeMarkdownV2("Each day saves in its marked mode (✓ on the active one):"),
		notify.EscapeMarkdownV2("  💾  Every {Sunday} — saves to user_plan.yaml, every future week (the default)"),
		notify.EscapeMarkdownV2("  📅  Just {Sun 26 Apr} — saves a one-time override for only that date; recurring plan untouched"),
		notify.EscapeMarkdownV2("Tap the other mode button to move the day — the previous save is undone automatically."),
		notify.EscapeMarkdownV2("  🗑  Remove one-time — shown under a day that has a one-time override saved; deletes it, so the weekly plan applies to that date again."),
		"",
		notify.EscapeMarkdownV2("Finish: just close the chat — everything is already saved. /setupcancel ends the session."),
	}
	_ = tgSendMessage(ctx, hc, base, chatID, strings.Join(headLines, "\n"), replyTo)

	for _, dayKey := range setupWeekdayOrder {
		row, ok := cands[dayKey]
		if !ok || len(row) == 0 {
			continue
		}
		dateLabel := setupDateLabel(dayKey, cfg, sess)
		kb, kbErr := buildSetupInlineKeyboard(dayKey, row, sess.Picks[dayKey], dateLabel, sess.dayMode(dayKey), hasOneTimeOverrideOn(cfg, sessionDateForDay(sess, dayKey, cfg.Location())))
		if kbErr != nil {
			return kbErr
		}
		title := setupDayMessageText(dayKey, cfg, sess)
		if err := tgSendMessageWithKeyboard(ctx, hc, base, chatID, title, 0, kb); err != nil {
			return err
		}
	}
	return nil
}

// nextWeekdayDate returns the next occurrence (today included) of the given
// weekday key in the config's timezone.
func nextWeekdayDate(dayKey string, cfg *config.Config) (time.Time, bool) {
	wd, ok := dayKeyToWeekday[strings.ToLower(dayKey)]
	if !ok {
		return time.Time{}, false
	}
	loc := cfg.Location()
	now := time.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	for i := 0; i < 14; i++ {
		d := start.AddDate(0, 0, i)
		if d.Weekday() == wd {
			return d, true
		}
	}
	return time.Time{}, false
}

// nextWeekdayDateLabel returns "Sun 19 Apr"-style text for the next occurrence
// of dayKey in the user's timezone, used as a subtle subtitle next to the
// weekday name in setup. Returns "" if the day key is unknown.
func nextWeekdayDateLabel(dayKey string, cfg *config.Config) string {
	d, ok := nextWeekdayDate(dayKey, cfg)
	if !ok {
		return ""
	}
	return d.Format("02 Jan")
}

// oneTimeOverrideNote describes, in plain text, the one-time override saved
// for the next occurrence of dayKey — "" when there is none. The /setup day
// messages render the weekly plan, so without this line a saved one-time
// change is invisible there even though the daemon will honor it.
func oneTimeOverrideNote(dayKey string, cfg *config.Config) string {
	d, ok := nextWeekdayDate(dayKey, cfg)
	if !ok {
		return ""
	}
	return oneTimeOverrideNoteOn(dayKey, cfg, d.Format("2006-01-02"))
}

// oneTimeOverrideNoteOn is oneTimeOverrideNote for an explicit ISO date —
// the occurrence a setup session is displaying, which may be later than the
// plain next occurrence when that day has no published classes.
func oneTimeOverrideNoteOn(dayKey string, cfg *config.Config, isoDate string) string {
	if cfg == nil || len(cfg.OneTimeOverrides) == 0 || isoDate == "" {
		return ""
	}
	ov, ok := cfg.OneTimeOverrides[isoDate]
	if !ok {
		return ""
	}
	d, err := time.ParseInLocation("2006-01-02", isoDate, cfg.Location())
	if err != nil {
		return ""
	}
	when := d.Format("02 Jan")
	if !ov.Enabled {
		return "📅 One-time " + when + ": rest — no class (overrides the weekly plan)"
	}
	opt := ""
	if len(ov.Options) > 0 {
		opt = strings.TrimSpace(ov.Options[0].Time + " " + ov.Options[0].Category)
	} else {
		t := ov.Time
		if t == "" {
			t = cfg.DefaultTime
		}
		opt = strings.TrimSpace(t + " " + ov.Category)
	}
	if opt == "" {
		return "📅 One-time " + when + ": saved (overrides the weekly plan)"
	}
	return "📅 One-time " + when + ": " + opt + " (overrides the weekly plan)"
}

// hasOneTimeOverride reports whether a one-time override is saved for the
// next occurrence of dayKey. Drives the "🗑 Remove one-time" button in the
// day's setup keyboard.
func hasOneTimeOverride(dayKey string, cfg *config.Config) bool {
	d, ok := nextWeekdayDate(dayKey, cfg)
	if !ok {
		return false
	}
	return hasOneTimeOverrideOn(cfg, d.Format("2006-01-02"))
}

// hasOneTimeOverrideOn reports whether a one-time override is saved for the
// given ISO date.
func hasOneTimeOverrideOn(cfg *config.Config, isoDate string) bool {
	if cfg == nil || len(cfg.OneTimeOverrides) == 0 || isoDate == "" {
		return false
	}
	_, ok := cfg.OneTimeOverrides[isoDate]
	return ok
}

// setupDateLabel renders the "02 Jan" label for the occurrence a setup
// session is displaying for dayKey (see sessionDateForDay), falling back to
// the plain next occurrence for sessions without a recorded date.
func setupDateLabel(dayKey string, cfg *config.Config, s *setupSession) string {
	if cfg == nil {
		return ""
	}
	iso := sessionDateForDay(s, dayKey, cfg.Location())
	if iso == "" {
		return ""
	}
	d, err := time.ParseInLocation("2006-01-02", iso, cfg.Location())
	if err != nil {
		return ""
	}
	return d.Format("02 Jan")
}

// setupButtonsPerRow controls keyboard width. Narrow phones truncate text
// when too many buttons share a row; 2 keeps labels fully readable.
const setupButtonsPerRow = 2

// setupDaySummaryLine renders the day's saved slots as one plain line,
// e.g. "Saved: 09:00 Weightlifting- Hall B + 21:00 Yoga- Hall A (extra)".
// Button marks are a plain ✓ for primary and extras alike; this line is
// where the primary-vs-extra distinction lives.
func setupDaySummaryLine(dayKey string, s *setupSession) string {
	picks := s.Picks[dayKey]
	cands := s.Candidates[dayKey]
	var parts []string
	for i, idx := range picks {
		if idx < 0 || idx >= len(cands) {
			continue
		}
		part := cands[idx].Time + " " + cands[idx].Category
		if i > 0 {
			part += " (extra)"
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "Nothing selected — rest day"
	}
	return "Saved: " + strings.Join(parts, " + ")
}

// setupDayMessageText composes a /setup day message: bold weekday, date
// label, optional one-time-override note, and the saved-slots summary
// line. Used for the initial send and for text edits after each toggle,
// so the summary can never drift from the buttons.
func setupDayMessageText(dayKey string, cfg *config.Config, s *setupSession) string {
	title := "*" + notify.EscapeMarkdownV2(prettyDayKey(dayKey)) + "*"
	if cfg != nil {
		if dl := setupDateLabel(dayKey, cfg, s); dl != "" {
			title += "  " + notify.EscapeMarkdownV2("· "+dl)
		}
		if note := oneTimeOverrideNoteOn(dayKey, cfg, sessionDateForDay(s, dayKey, cfg.Location())); note != "" {
			title += "\n" + notify.EscapeMarkdownV2(note)
		}
	}
	title += "\n" + notify.EscapeMarkdownV2(setupDaySummaryLine(dayKey, s))
	return title
}

// buildSetupInlineKeyboard returns Telegram inline_keyboard rows; button text
// is capped at 64 chars. prefix shows selection state: a plain "✓ " for
// every selected class — primary and extras look identical on the buttons
// (the primary-vs-extra distinction lives in the day's summary line, not
// in the marks), "○ " when off. Appends a
// mode-row with the two save scopes: "💾 Every {Sunday}" saves the day
// to user_plan.yaml; "📅 Just {Sun 26 Apr}" saves a one-time override for
// that specific date. The active mode (auto-save target for candidate taps)
// carries a trailing ✓. Callers pass `dateLabel` for the one-time button
// ("26 Apr" style); leave empty to omit the one-time button. When a one-time
// override is already saved for that date (onceSaved), a final row offers
// "🗑 Remove one-time" (callback sx|<dayKey>), which deletes the override so
// the weekly plan applies again.
func buildSetupInlineKeyboard(dayKey string, row []setupCandidate, picks []int, dateLabel, mode string, onceSaved bool) ([][]map[string]string, error) {
	inPick := make(map[int]bool, len(picks))
	for _, idx := range picks {
		inPick[idx] = true
	}
	var kb [][]map[string]string
	var cur []map[string]string
	for i, c := range row {
		prefix := "○ "
		if inPick[i] {
			prefix = "✓ "
		}
		cb := fmt.Sprintf("s|%s|%d", dayKey, i)
		if len(cb) > 64 {
			return nil, fmt.Errorf("callback_data too long for %s idx %d", dayKey, i)
		}
		btn := map[string]string{
			"text":          truncateRunes(prefix+c.Label, 64),
			"callback_data": cb,
		}
		cur = append(cur, btn)
		if len(cur) >= setupButtonsPerRow {
			kb = append(kb, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		kb = append(kb, cur)
	}

	// Mode-row: both scopes stay visible; the active one (where candidate
	// taps auto-save) is marked with a trailing ✓.
	pretty := prettyDayKey(dayKey)
	persistentLabel := "💾 Every " + pretty
	if mode != setupModeOnce {
		persistentLabel += " ✓"
	}
	saveRow := []map[string]string{
		{
			"text":          truncateRunes(persistentLabel, 64),
			"callback_data": "sp|" + dayKey,
		},
	}
	if strings.TrimSpace(dateLabel) != "" {
		onceLabel := "📅 Just " + pretty[:3] + " " + dateLabel
		if mode == setupModeOnce {
			onceLabel += " ✓"
		}
		saveRow = append(saveRow, map[string]string{
			"text":          truncateRunes(onceLabel, 64),
			"callback_data": "so|" + dayKey,
		})
	}
	kb = append(kb, saveRow)

	if onceSaved {
		removeLabel := "🗑 Remove one-time"
		if strings.TrimSpace(dateLabel) != "" {
			removeLabel += " " + dateLabel
		}
		kb = append(kb, []map[string]string{
			{
				"text":          truncateRunes(removeLabel, 64),
				"callback_data": "sx|" + dayKey,
			},
		})
	}

	return kb, nil
}

// handleSetupCallback dispatches inline-button presses from the /setup
// keyboard. Three payload shapes:
//
//	s|<dayKey>|<idx>   toggle pick — updates session, auto-saves in the
//	                   day's current mode, edits keyboard in place
//	sp|<dayKey>        switch the day's mode to persistent (recurring plan)
//	                   and save the current pick there
//	so|<dayKey>        switch the day's mode to one-time (next occurrence
//	                   only) and save the current pick there
//
// Auto-save: there is no separate commit step. Mode switches restore the
// scope being left from the session snapshot, so a day never ends up saved
// in both files by accident. The session is NOT deleted on a save, so the
// user can keep editing other days in the same /setup flow.
func handleSetupCallback(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery) error {
	data := strings.TrimSpace(cq.Data)
	switch {
	case strings.HasPrefix(data, "s|"):
		return handleSetupToggle(ctx, hc, base, cq, data)
	case strings.HasPrefix(data, "sp|"):
		return handleSetupSavePersistent(ctx, hc, base, cq, data)
	case strings.HasPrefix(data, "so|"):
		return handleSetupSaveOnce(ctx, hc, base, cq, data)
	case strings.HasPrefix(data, "sx|"):
		return handleSetupRemoveOnce(ctx, hc, base, cq, data)
	default:
		return tgAnswerCallback(ctx, hc, base, cq.ID, "ignored")
	}
}

// handleSetupToggle — "s|<dayKey>|<idx>" — flips a candidate in/out of Picks.
func handleSetupToggle(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery, data string) error {
	parts := strings.Split(data, "|")
	if len(parts) != 3 {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "bad payload")
	}
	dayKey := strings.ToLower(parts[1])
	idx, err := strconv.Atoi(parts[2])
	if err != nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "bad index")
	}
	s, err := readSetupSession()
	if err != nil || s == nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "no session; run /setup")
	}
	cands := s.Candidates[dayKey]
	if idx < 0 || idx >= len(cands) {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "stale button; /setup again")
	}
	action := togglePick(s, dayKey, idx)
	if err := writeSetupSession(s); err != nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "save failed")
	}
	// Auto-save: the tap itself commits, in the day's current mode.
	summary, isoDate, serr := autoSaveDay(cfgPath, dayKey, s)
	ack := action
	if serr != nil {
		ack = "⚠ save failed: " + serr.Error()
	} else if s.dayMode(dayKey) == setupModeOnce {
		ack = "✓ saved · just " + isoDate + " · " + summary
	} else {
		ack = "✓ saved · every " + prettyDayKey(dayKey) + " · " + summary
	}
	if cq.Message != nil {
		row := s.Candidates[dayKey]
		cfg, _ := loadValidatedForCallback()
		dateLabel := ""
		hasOverride := false
		if cfg != nil {
			dateLabel = setupDateLabel(dayKey, cfg, s)
			hasOverride = hasOneTimeOverrideOn(cfg, sessionDateForDay(s, dayKey, cfg.Location()))
		}
		kb, err := buildSetupInlineKeyboard(dayKey, row, s.Picks[dayKey], dateLabel, s.dayMode(dayKey), hasOverride)
		if err == nil {
			edited := false
			if cfg != nil {
				// Refresh the summary line together with the buttons so
				// the day's saved slots (incl. extras) are always visible.
				text := setupDayMessageText(dayKey, cfg, s)
				if err := tgEditMessageTextWithKeyboard(ctx, hc, base, cq.Message.Chat.ID, cq.Message.MessageID, text, kb); err != nil {
					fmt.Printf("[telegram-bot] editMessageText: %v\n", err)
				} else {
					edited = true
				}
			}
			if !edited {
				if err := tgEditMessageReplyMarkup(ctx, hc, base, cq.Message.Chat.ID, cq.Message.MessageID, kb); err != nil {
					fmt.Printf("[telegram-bot] editMessageReplyMarkup: %v\n", err)
				}
			}
		}
	}
	return tgAnswerCallback(ctx, hc, base, cq.ID, ack)
}

// handleSetupSavePersistent — "sp|<dayKey>" — switches the day's auto-save
// mode to persistent and saves the current pick to user_plan.yaml. If the
// day was saving as one-time, that override is restored to its session-start
// value first. Session is preserved so the user can keep editing.
func handleSetupSavePersistent(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery, data string) error {
	parts := strings.SplitN(data, "|", 2)
	if len(parts) != 2 {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "bad payload")
	}
	dayKey := strings.ToLower(parts[1])
	s, err := readSetupSession()
	if err != nil || s == nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "no session; run /setup")
	}
	summary, _, serr := switchDayMode(cfgPath, dayKey, setupModePersistent, s)
	if serr != nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "save failed: "+serr.Error())
	}
	_ = writeSetupSession(s)
	editSetupKeyboard(ctx, hc, base, cq, s, dayKey)
	_ = tgAnswerCallback(ctx, hc, base, cq.ID, "✓ "+prettyDayKey(dayKey)+" now saves every week")
	if cq.Message != nil {
		body := "*Mode: recurring*\n" + notify.EscapeMarkdownV2(summary) +
			"\n" + notify.EscapeMarkdownV2("Written to "+userPlanOverlayPath()+
				". Applies every future "+prettyDayKey(dayKey)+" until you change it. Further taps on this day keep saving here.")
		if err := tgSendMessage(ctx, hc, base, cq.Message.Chat.ID, body, 0); err != nil {
			// The save already committed; a failed confirmation message
			// must not surface as a failed save.
			fmt.Printf("[telegram-bot] recurring mode message: %v\n", err)
		}
	}
	return nil
}

// handleSetupSaveOnce — "so|<dayKey>" — switches the day's auto-save mode to
// one-time and saves the current pick as an override for the next occurrence
// of that weekday. If the day was saving as persistent, the plan entry is
// restored to its session-start value first. Recurring plan ends untouched.
func handleSetupSaveOnce(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery, data string) error {
	parts := strings.SplitN(data, "|", 2)
	if len(parts) != 2 {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "bad payload")
	}
	dayKey := strings.ToLower(parts[1])
	s, err := readSetupSession()
	if err != nil || s == nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "no session; run /setup")
	}
	summary, isoDate, serr := switchDayMode(cfgPath, dayKey, setupModeOnce, s)
	if serr != nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "save failed: "+serr.Error())
	}
	_ = writeSetupSession(s)
	editSetupKeyboard(ctx, hc, base, cq, s, dayKey)
	_ = tgAnswerCallback(ctx, hc, base, cq.ID, "✓ "+prettyDayKey(dayKey)+" now saves one-time only")
	if cq.Message != nil {
		body := "*Mode: one\\-time override*\n" + notify.EscapeMarkdownV2(summary) +
			"\n" + notify.EscapeMarkdownV2("Applies only on "+isoDate+". Written to "+
				oneTimeOverridesPath()+". Recurring plan in user_plan.yaml is untouched. Further taps on this day keep saving here.")
		if err := tgSendMessage(ctx, hc, base, cq.Message.Chat.ID, body, 0); err != nil {
			// The save already committed; a failed confirmation message
			// must not surface as a failed save.
			fmt.Printf("[telegram-bot] one-time mode message: %v\n", err)
		}
	}
	return nil
}

// handleSetupRemoveOnce — "sx|<dayKey>" — deletes the one-time override
// saved for the next occurrence of that weekday ("changed my mind"): the
// weekly plan governs the date again. Session is preserved so the user can
// keep editing other days in the same /setup flow.
func handleSetupRemoveOnce(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery, data string) error {
	parts := strings.SplitN(data, "|", 2)
	if len(parts) != 2 {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "bad payload")
	}
	dayKey := strings.ToLower(parts[1])
	s, err := readSetupSession()
	if err != nil || s == nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "no session; run /setup")
	}
	isoDate, serr := removeOneTimeForDay(cfgPath, dayKey, s)
	if serr != nil {
		return tgAnswerCallback(ctx, hc, base, cq.ID, "remove failed: "+serr.Error())
	}
	_ = writeSetupSession(s)
	editSetupKeyboard(ctx, hc, base, cq, s, dayKey)
	_ = tgAnswerCallback(ctx, hc, base, cq.ID, "✓ one-time removed · "+isoDate)
	if cq.Message != nil {
		body := "*One\\-time removed*\n" + notify.EscapeMarkdownV2(
			"The one-time override for "+isoDate+" is deleted. The weekly plan applies to "+
				prettyDayKey(dayKey)+" again.")
		if err := tgSendMessage(ctx, hc, base, cq.Message.Chat.ID, body, 0); err != nil {
			// The removal already committed; a failed confirmation
			// message must not surface as a failed removal.
			fmt.Printf("[telegram-bot] remove-once message: %v\n", err)
		}
	}
	return nil
}

// editSetupKeyboard re-renders a day's inline keyboard in place (used after
// a mode switch so the ✓ marker moves to the newly active mode button).
func editSetupKeyboard(ctx context.Context, hc *http.Client, base string, cq *tgCallbackQuery, s *setupSession, dayKey string) {
	if cq.Message == nil {
		return
	}
	cfg, _ := loadValidatedForCallback()
	dateLabel := ""
	hasOverride := false
	if cfg != nil {
		dateLabel = setupDateLabel(dayKey, cfg, s)
		hasOverride = hasOneTimeOverrideOn(cfg, sessionDateForDay(s, dayKey, cfg.Location()))
	}
	kb, err := buildSetupInlineKeyboard(dayKey, s.Candidates[dayKey], s.Picks[dayKey], dateLabel, s.dayMode(dayKey), hasOverride)
	if err != nil {
		return
	}
	if err := tgEditMessageReplyMarkup(ctx, hc, base, cq.Message.Chat.ID, cq.Message.MessageID, kb); err != nil {
		fmt.Printf("[telegram-bot] editMessageReplyMarkup: %v\n", err)
	}
}

// loadValidatedForCallback is a tolerant loader used when we only need the
// timezone for a date-label lookup. Returns nil on any error rather than
// propagating — the caller falls back to a date-less keyboard.
func loadValidatedForCallback() (*config.Config, error) {
	return loadValidated()
}

func handleSetupDone(ctx context.Context, hc *http.Client, base string, chatID, replyTo int64) error {
	s, err := readSetupSession()
	if err != nil || s == nil {
		return tgSendMessage(ctx, hc, base, chatID,
			"*Nothing to save*\n"+notify.EscapeMarkdownV2("Run /setup first."), replyTo)
	}
	// Auto-save already committed every tap; /setupdone re-saves each day in
	// its current mode as a final sync, then ends the session.
	var failed []string
	for _, dayKey := range setupWeekdayOrder {
		if len(s.Candidates[dayKey]) == 0 {
			continue
		}
		if _, _, err := autoSaveDay(cfgPath, dayKey, s); err != nil {
			failed = append(failed, dayKey+": "+err.Error())
		}
	}
	if len(failed) > 0 {
		msg := "*Save failed*\n" + notify.EscapeMarkdownV2(strings.Join(failed, "\n"))
		return tgSendMessage(ctx, hc, base, chatID, msg, replyTo)
	}
	_ = deleteSetupSession()
	ok := "*Saved*\n" + notify.EscapeMarkdownV2("Every day saved in its marked mode (💾 recurring / 📅 one-time). The daemon reloads the files every tick; no restart required.")
	if err := tgSendMessage(ctx, hc, base, chatID, ok, replyTo); err != nil {
		plain := "Saved. (Telegram formatted message failed: " + err.Error() + ")"
		return tgSendMessagePlain(ctx, hc, base, chatID, plain, replyTo)
	}
	return nil
}

func handleSetupCancel(ctx context.Context, hc *http.Client, base string, chatID, replyTo int64) error {
	_ = deleteSetupSession()
	return tgSendMessage(ctx, hc, base, chatID,
		"*Session ended*\n"+notify.EscapeMarkdownV2("Setup session cleared. Note: with auto-save, anything you tapped is already saved — cancel only ends the session."), replyTo)
}

func prettyDayKey(dayKey string) string {
	if dayKey == "" {
		return dayKey
	}
	return strings.ToUpper(dayKey[:1]) + dayKey[1:]
}
