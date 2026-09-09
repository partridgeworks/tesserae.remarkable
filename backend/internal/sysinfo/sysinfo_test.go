package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func writePowerSupply(t *testing.T, root, name, typ, capacity, status, uv string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"type": typ, "capacity": capacity, "status": status, "voltage_now": uv} {
		if v == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadBatteryPrefersSystemBattery(t *testing.T) {
	root := t.TempDir()
	writePowerSupply(t, root, "a_marker", "Wireless", "42", "Unknown", "")
	writePowerSupply(t, root, "max77818_battery", "Battery", "96", "Discharging", "4274375")
	b := ReadBatteryAt(root)
	if b.Percent != 96 || b.Status != "Discharging" || b.Millivolts() != 4274 || b.Charging() {
		t.Fatalf("unexpected battery: %+v", b)
	}
}

func TestReadBatteryUnavailable(t *testing.T) {
	b := ReadBatteryAt(t.TempDir())
	if b.Available || b.Percent != -1 {
		t.Fatalf("expected unavailable battery: %+v", b)
	}
}

func TestReadMACPrefersWlan0AndRejectsPlaceholders(t *testing.T) {
	root := t.TempDir()
	for name, addr := range map[string]string{"eth0": "02:11:22:33:44:55", "wlan0": "D4:12:43:D5:95:4C", "lo": "00:00:00:00:00:00"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "address"), []byte(addr+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := ReadMACAt(root); got != "d4:12:43:d5:95:4c" {
		t.Fatalf("got %q", got)
	}
}
