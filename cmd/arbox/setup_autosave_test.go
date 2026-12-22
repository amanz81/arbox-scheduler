package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"arbox-scheduler/internal/config"
)

// readOverlayDays / readOverridesMap are small readers for the autosave tests.
func readOverlayDays(t *testing.T) map[string]config.DayConfig {
	t.Helper()
	raw, err := os.ReadFile(userPlanOverlayPath())
	if err != nil {
		t.Fatalf("read overlay: %v", err)
	}
	var wrap struct {
		Days map[string]config.DayConfig `yaml:"days"`
	}
	if err := yaml.Unmarshal(raw, &wrap); err != nil {
		t.Fatalf("overlay unparseable: %v", err)
	}
	return wrap.Days
}

func readOverridesMap(t *testing.T) map[string]config.DayConfig {
	t.Helper()
	raw, err := os.ReadFile(oneTimeOverridesPath())
	if err != nil {
		t.Fatalf("read overrides: %v", err)
	}
	var wrap struct {
		Overrides map[string]config.DayConfig `yaml:"overrides"`
	}
	if err := yaml.Unmarshal(raw, &wrap); err != nil {
		t.Fatalf("overrides unparseable: %v", err)
	}
	return wrap.Overrides
}

func nextSundayISO(t *testing.T) string {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		t.Fatal(err)
	}
	return nextDateForDayKey("sunday", loc)
}

func TestAutoSaveDay_DefaultMode_WritesPlanOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	s := mkSetupSession("sunday")
	if _, _, err := autoSaveDay(cfgPath, "sunday", s); err != nil {
		t.Fatalf("autoSaveDay failed: %v", err)
	}
	days := readOverlayDays(t)
	sun, ok := days["sunday"]
	if !ok || !sun.Enabled || len(sun.Options) != 1 || sun.Options[0].Category != "Hall A" {
		t.Errorf("overlay sunday wrong: %+v (present=%v)", sun, ok)
	}
	if _, err := os.Stat(oneTimeOverridesPath()); !os.IsNotExist(err) {
		t.Errorf("persistent auto-save must not create an overrides file")
	}
}

func TestAutoSaveDay_OnceMode_WritesOverrideOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	s := mkSetupSession("sunday")
	s.setDayMode("sunday", setupModeOnce)
	_, isoDate, err := autoSaveDay(cfgPath, "sunday", s)
	if err != nil {
		t.Fatalf("autoSaveDay failed: %v", err)
	}
	if isoDate != nextSundayISO(t) {
		t.Errorf("isoDate = %q, want next Sunday %q", isoDate, nextSundayISO(t))
	}
	ov := readOverridesMap(t)
	entry, ok := ov[isoDate]
	if !ok || !entry.Enabled || entry.Options[0].Category != "Hall A" {
		t.Errorf("override wrong: %+v (present=%v)", entry, ok)
	}
	if _, err := os.Stat(userPlanOverlayPath()); !os.IsNotExist(err) {
		t.Errorf("one-time auto-save must not create the plan overlay")
	}
}

func TestSwitchDayMode_PersistentToOnce_RestoresPlan(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	// Session-start plan for Sunday was Hall B; snapshot holds it.
	orig := config.DayConfig{Enabled: true, Options: []config.ClassOption{{Time: "08:00", Category: "Hall B"}}}
	s := mkSetupSession("sunday") // pick = Hall A (index 1)
	s.PlanSnapshot = map[string]*config.DayConfig{"sunday": &orig}
	s.OverrideSnapshot = map[string]*config.DayConfig{nextSundayISO(t): nil}

	// User taps Hall A → auto-saved to the plan.
	if _, _, err := autoSaveDay(cfgPath, "sunday", s); err != nil {
		t.Fatalf("autoSaveDay failed: %v", err)
	}
	if got := readOverlayDays(t)["sunday"]; len(got.Options) != 1 || got.Options[0].Category != "Hall A" {
		t.Fatalf("after tap, overlay should hold Hall A, got %+v", got)
	}

	// User switches the day to one-time → plan restored, override written.
	if _, _, err := switchDayMode(cfgPath, "sunday", setupModeOnce, s); err != nil {
		t.Fatalf("switchDayMode failed: %v", err)
	}
	if got := readOverlayDays(t)["sunday"]; len(got.Options) != 1 || got.Options[0].Category != "Hall B" {
		t.Errorf("plan should be restored to Hall B, got %+v", got)
	}
	ov := readOverridesMap(t)
	entry, ok := ov[nextSundayISO(t)]
	if !ok || !entry.Enabled || entry.Options[0].Category != "Hall A" {
		t.Errorf("override should hold Hall A, got %+v (present=%v)", entry, ok)
	}
	if s.dayMode("sunday") != setupModeOnce {
		t.Errorf("mode should be once after switch")
	}
}

func TestSwitchDayMode_OnceToPersistent_RemovesSessionOverride(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	s := mkSetupSession("sunday")
	s.setDayMode("sunday", setupModeOnce)
	s.PlanSnapshot = map[string]*config.DayConfig{"sunday": nil}
	s.OverrideSnapshot = map[string]*config.DayConfig{nextSundayISO(t): nil}

	if _, _, err := autoSaveDay(cfgPath, "sunday", s); err != nil {
		t.Fatalf("autoSaveDay failed: %v", err)
	}
	if _, ok := readOverridesMap(t)[nextSundayISO(t)]; !ok {
		t.Fatalf("override should exist after one-time auto-save")
	}

	if _, _, err := switchDayMode(cfgPath, "sunday", setupModePersistent, s); err != nil {
		t.Fatalf("switchDayMode failed: %v", err)
	}
	if _, ok := readOverridesMap(t)[nextSundayISO(t)]; ok {
		t.Errorf("session-written override should be removed after switching to persistent")
	}
	if got := readOverlayDays(t)["sunday"]; !got.Enabled || got.Options[0].Category != "Hall A" {
		t.Errorf("plan should hold Hall A after switch, got %+v", got)
	}
}

func TestSwitchDayMode_OnceToPersistent_RestoresPreexistingOverride(t *testing.T) {
	dir := t.TempDir()
	cfgPath := tmpCfgYAML(t, dir)
	t.Setenv("ARBOX_ENV_FILE", filepath.Join(dir, ".env"))
	t.Setenv("ARBOX_OVERRIDES_FILE", filepath.Join(dir, "overrides.yaml"))

	// Before the session, next Sunday already had a rest-day override.
	pre := config.DayConfig{Enabled: false}
	s := mkSetupSession("sunday")
	s.setDayMode("sunday", setupModeOnce)
	s.PlanSnapshot = map[string]*config.DayConfig{"sunday": nil}
	s.OverrideSnapshot = map[string]*config.DayConfig{nextSundayISO(t): &pre}

	if _, _, err := autoSaveDay(cfgPath, "sunday", s); err != nil {
		t.Fatalf("autoSaveDay failed: %v", err)
	}
	if _, _, err := switchDayMode(cfgPath, "sunday", setupModePersistent, s); err != nil {
		t.Fatalf("switchDayMode failed: %v", err)
	}
	entry, ok := readOverridesMap(t)[nextSundayISO(t)]
	if !ok {
		t.Fatalf("pre-existing override should be restored, not deleted")
	}
	if entry.Enabled {
		t.Errorf("restored override should be the disabled original, got %+v", entry)
	}
}
