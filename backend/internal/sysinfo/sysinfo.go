// Package sysinfo reads the tablet facts the heartbeat reports: battery,
// charger state, Wi-Fi MAC, IP address and signal strength.
package sysinfo

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const PowerSupplyRoot = "/sys/class/power_supply"

// Battery is one reading of the tablet's own cell.
type Battery struct {
	Percent   int    // -1 when unavailable
	Status    string // Charging, Discharging, Full, Not charging, or ""
	Volts     float64
	Available bool
}

// Charging reports whether the tablet is on external power.
func (b Battery) Charging() bool {
	switch b.Status {
	case "Charging", "Full":
		return true
	}
	return false
}

// Millivolts returns the cell voltage as an integer for the heartbeat.
func (b Battery) Millivolts() int {
	if b.Volts <= 0 {
		return 0
	}
	return int(b.Volts*1000 + 0.5)
}

func ReadBattery() Battery { return ReadBatteryAt(PowerSupplyRoot) }

// ReadBatteryAt picks the supply that reports the tablet's own charge. The
// Paper Pro also exposes marker accessories as Wireless supplies and a charger
// IC as a second "Battery" without a capacity file, so percentage, status and
// voltage must all come from the one supply that reports a usable capacity.
func ReadBatteryAt(root string) Battery {
	dir, percent := systemBattery(root)
	if dir == "" {
		return Battery{Percent: -1}
	}
	b := Battery{Percent: percent, Status: readTrimmed(filepath.Join(dir, "status")), Available: true}
	if microvolts, err := strconv.ParseInt(readTrimmed(filepath.Join(dir, "voltage_now")), 10, 64); err == nil && microvolts > 0 {
		b.Volts = float64(microvolts) / 1_000_000
	}
	return b
}

func systemBattery(root string) (string, int) {
	paths, _ := filepath.Glob(filepath.Join(root, "*", "capacity"))
	sort.Strings(paths)
	var fallbackDir string
	fallbackPercent := -1
	for _, p := range paths {
		dir := filepath.Dir(p)
		v, err := strconv.Atoi(readTrimmed(p))
		if err != nil || v < 0 || v > 100 {
			continue
		}
		if readTrimmed(filepath.Join(dir, "type")) == "Battery" {
			return dir, v
		}
		if fallbackDir == "" {
			fallbackDir, fallbackPercent = dir, v
		}
	}
	return fallbackDir, fallbackPercent
}

// ReadMAC returns the Wi-Fi MAC address, preferring wlan0.
func ReadMAC() string { return ReadMACAt("/sys/class/net") }

func ReadMACAt(root string) string {
	paths, _ := filepath.Glob(filepath.Join(root, "*", "address"))
	sort.SliceStable(paths, func(i, j int) bool {
		return filepath.Base(filepath.Dir(paths[i])) == "wlan0" && filepath.Base(filepath.Dir(paths[j])) != "wlan0"
	})
	for _, p := range paths {
		name := filepath.Base(filepath.Dir(p))
		if name == "lo" {
			continue
		}
		value := strings.ToLower(readTrimmed(p))
		hardware, err := net.ParseMAC(value)
		if err == nil && len(hardware) == 6 && value != "00:00:00:00:00:00" && value != "ff:ff:ff:ff:ff:ff" {
			return value
		}
	}
	return ""
}

// ReadIP returns the tablet's first non-loopback IPv4 address.
func ReadIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	sort.SliceStable(ifaces, func(i, j int) bool { return ifaces[i].Name == "wlan0" && ifaces[j].Name != "wlan0" })
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				return ipn.IP.String()
			}
		}
	}
	return ""
}

// WiFiUp reports whether wlan0 is administratively and operationally up.
func WiFiUp() bool { return readTrimmed("/sys/class/net/wlan0/operstate") == "up" }

var (
	rssiMu        sync.Mutex
	rssiValue     int
	rssiFetchedAt time.Time
	rssiPattern   = regexp.MustCompile(`signal:\s*(-?\d+)\s*dBm`)
)

// ReadRSSI reports the Wi-Fi signal in dBm, or 0 when unknown. This firmware
// leaves /proc/net/wireless empty, so the value comes from iw. It is cached
// for a minute because state updates are frequent.
func ReadRSSI() int {
	rssiMu.Lock()
	defer rssiMu.Unlock()
	if time.Since(rssiFetchedAt) < time.Minute {
		return rssiValue
	}
	rssiFetchedAt = time.Now()
	rssiValue = 0
	if !WiFiUp() {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	iw := "/usr/sbin/iw"
	if _, err := os.Stat(iw); err != nil {
		iw = "iw"
	}
	out, err := exec.CommandContext(ctx, iw, "dev", "wlan0", "link").Output()
	if err != nil {
		return 0
	}
	if m := rssiPattern.FindSubmatch(out); len(m) == 2 {
		rssiValue, _ = strconv.Atoi(string(m[1]))
	}
	return rssiValue
}

func readTrimmed(p string) string {
	b, e := os.ReadFile(p)
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ReadTrimmed exposes the sysfs helper for diagnostics.
func ReadTrimmed(p string) string { return readTrimmed(p) }
