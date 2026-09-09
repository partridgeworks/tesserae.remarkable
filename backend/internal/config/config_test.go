package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveLoadAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := Defaults()
	c.ServerURL = "http://192.168.1.4:8765/"
	c.DeviceID = "remarkable-abc123"
	c.DeviceToken = "tok"
	c.PairedServerURL = "http://192.168.1.4:8765"
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", st.Mode().Perm())
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ServerURL != "http://192.168.1.4:8765" || loaded.DeviceToken != "tok" || !loaded.Paired() {
		t.Fatalf("unexpected: %+v", loaded)
	}
}

func TestChangingServerDropsToken(t *testing.T) {
	c := Defaults()
	c.ServerURL = "http://tesserae.local:8765"
	c.DeviceID = "rm"
	c.DeviceToken = "tok"
	c.PairedServerURL = "http://192.168.1.4:8765"
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.DeviceToken != "" || c.Paired() {
		t.Fatalf("token should be dropped when the server changes: %+v", c)
	}
}

func TestDefaultsAreBatteryFriendly(t *testing.T) {
	c := Defaults()
	if c.PowerMode != PowerAuto || c.ChargingAwakeHours != 4 || !c.ActiveSuspend || c.MinimumRefreshSeconds != 60 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestLocalHTTPAllowedPublicRefused(t *testing.T) {
	for _, u := range []string{"http://192.168.1.4:8765", "http://10.0.0.5", "http://172.16.3.9:8765", "http://tesserae.local:8765", "http://wyse1:8765", "http://localhost:8765", "http://[fd00::1]:8765", "https://dash.example.com"} {
		if err := ValidateRemoteURL(u, false); err != nil {
			t.Errorf("%s should be allowed: %v", u, err)
		}
	}
	for _, u := range []string{"http://example.com", "http://8.8.8.8:8765", "ftp://192.168.1.4", "http://user:pw@192.168.1.4"} {
		if err := ValidateRemoteURL(u, false); err == nil {
			t.Errorf("%s should be refused", u)
		}
	}
	if err := ValidateRemoteURL("http://example.com", true); err != nil {
		t.Errorf("explicit allow should accept a public HTTP host: %v", err)
	}
}

func TestNormalizeRejectsPathsAndBadIDs(t *testing.T) {
	c := Defaults()
	c.ServerURL = "http://192.168.1.4:8765/api"
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("expected an origin error, got %v", err)
	}
	c = Defaults()
	c.DeviceID = "1bad"
	if err := c.Normalize(); err == nil {
		t.Fatal("expected a device id error")
	}
	c = Defaults()
	c.DeviceID = "Remarkable-2"
	if err := c.Normalize(); err != nil || c.DeviceID != "remarkable-2" {
		t.Fatalf("ids are lowercased: %q %v", c.DeviceID, err)
	}
}

func TestNormalizeClampsPowerSettings(t *testing.T) {
	c := Defaults()
	c.PowerMode = "nonsense"
	c.SuspendGraceSeconds = 1
	c.WakeLeadSeconds = 999
	c.MinimumRefreshSeconds = 5
	c.ChargingAwakeHours = -1
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.PowerMode != PowerAuto || c.SuspendGraceSeconds != 5 || c.WakeLeadSeconds != 120 || c.MinimumRefreshSeconds != 30 || c.ChargingAwakeHours != 4 {
		t.Fatalf("unexpected clamps: %+v", c)
	}
}

func TestBrightnessScheduleStartsOnMondayAndUsesHalfHours(t *testing.T) {
	c := Defaults()
	c.UseSystemBrightness = false
	c.BrightnessScheduleEnabled = true
	c.BrightnessSchedule = make([]int, BrightnessScheduleSize)
	for i := range c.BrightnessSchedule {
		c.BrightnessSchedule[i] = -1
	}
	c.BrightnessSchedule[(9*2+1)*7+0] = 35 // Monday 09:30
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, time.March, 2, 9, 45, 0, 0, time.UTC)
	if got, ok := c.ScheduledBrightness(monday); !ok || got != 35 {
		t.Fatalf("got %d %v", got, ok)
	}
	if _, ok := c.ScheduledBrightness(monday.Add(30 * time.Minute)); ok {
		t.Fatal("next slot should be unset")
	}
}

func TestPaletteFallsBackToPanel(t *testing.T) {
	c := Defaults()
	if got := c.PaletteOr([]string{"#000", "#fff"}); len(got) != 2 {
		t.Fatalf("panel palette should win: %v", got)
	}
	c.DitherPalette = []string{"#123456"}
	if got := c.PaletteOr([]string{"#000"}); got[0] != "#123456" {
		t.Fatalf("configured palette should win: %v", got)
	}
}
