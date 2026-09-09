package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Power modes decide whether the tablet is put into deep suspend between
// refreshes.
const (
	PowerAuto  = "auto"  // sleep on battery; stay awake while charging (bounded by ChargingAwakeHours)
	PowerSleep = "sleep" // always sleep between refreshes
	PowerAwake = "awake" // never suspend from the app
)

type Config struct {
	// Server and pairing. The token is written once the device is registered
	// and is never returned to the frontend or diagnostics.
	ServerURL         string `json:"server_url"`
	AllowInsecureHTTP bool   `json:"allow_insecure_http"`
	DeviceID          string `json:"device_id"`
	DeviceName        string `json:"device_name"`
	DeviceToken       string `json:"device_token,omitempty"`
	PairedKind        string `json:"paired_kind,omitempty"`
	PairedServerURL   string `json:"paired_server_url,omitempty"`

	// Power.
	PowerMode           string `json:"power_mode"`
	ChargingAwakeHours  int    `json:"charging_awake_hours"`
	ActiveSuspend       bool   `json:"active_suspend"`
	SuspendGraceSeconds int    `json:"suspend_grace_seconds"`
	WakeLeadSeconds     int    `json:"wake_lead_seconds"`
	// MinimumRefreshSeconds floors the server's poll interval; the battery
	// saver stretches it once the battery falls to BatterySaverPercent while
	// unplugged. Zero disables the saver.
	MinimumRefreshSeconds int `json:"minimum_refresh_seconds"`
	BatterySaverPercent   int `json:"battery_saver_percent"`

	// Display.
	FitMode     string `json:"fit_mode"`
	Orientation string `json:"orientation"`
	Invert      bool   `json:"invert"`
	// Dither is "off" or "auto". Auto applies Floyd-Steinberg error diffusion to
	// DitherPalette when a PNG frame contains more colours than the panel can
	// show. Frames the server already dithered (.bin) are never re-dithered.
	Dither        string   `json:"dither"`
	DitherPalette []string `json:"dither_palette,omitempty"`

	// Front light (Paper Pro).
	UseSystemBrightness       bool  `json:"use_system_brightness"`
	RestoreBrightnessOnExit   bool  `json:"restore_brightness_on_exit"`
	BrightnessPercent         int   `json:"brightness_percent"`
	BrightnessScheduleEnabled bool  `json:"brightness_schedule_enabled"`
	BrightnessSchedule        []int `json:"brightness_schedule,omitempty"`

	// Behaviour.
	StartWithCacheOffline bool   `json:"start_with_cache_offline"`
	ForwardLogs           bool   `json:"forward_logs"`
	LoggingLevel          string `json:"logging_level"`
	HistoryLimit          int    `json:"history_limit"`
	// UpdateCheck contacts the GitHub releases API. It is off by default because
	// it is the only outbound request not directed at the configured server.
	UpdateCheck bool `json:"update_check"`
}

// DefaultDitherPalette approximates the Paper Pro colour panel. Override it in
// config.json if a firmware renders a different set.
var DefaultDitherPalette = []string{"#000000", "#ffffff", "#c33124", "#e6b422", "#2a5caa", "#2f7a4a"}

const (
	BatterySaverMultiplier = 4
	BatterySaverMaxRefresh = 6 * time.Hour
	BrightnessSlotsPerDay  = 48
	BrightnessScheduleSize = 7 * BrightnessSlotsPerDay
	MaxRefresh             = 7 * 24 * time.Hour
)

// DeviceIDPattern is the id rule Tesserae enforces everywhere a device id is
// accepted.
var DeviceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

func Defaults() Config {
	return Config{
		PowerMode: PowerAuto, ChargingAwakeHours: 4, ActiveSuspend: true,
		SuspendGraceSeconds: 20, WakeLeadSeconds: 10,
		MinimumRefreshSeconds: 60, BatterySaverPercent: 20,
		FitMode: "fit", Orientation: "auto", Dither: "off",
		UseSystemBrightness: true, RestoreBrightnessOnExit: true, BrightnessPercent: 50,
		StartWithCacheOffline: true, ForwardLogs: true,
		LoggingLevel: "info", HistoryLimit: 30,
	}
}

// Paired reports whether the device holds a token for the configured server.
func (c Config) Paired() bool {
	return c.DeviceToken != "" && c.DeviceID != "" && c.ServerURL != "" && (c.PairedServerURL == "" || c.PairedServerURL == c.ServerURL)
}

// ScheduledBrightness returns the front-light percentage assigned to at. The
// schedule is stored row-major (one half-hour across Monday through Sunday),
// matching the grid shown on the tablet. A value of -1 means use the default.
func (c Config) ScheduledBrightness(at time.Time) (int, bool) {
	if !c.BrightnessScheduleEnabled || len(c.BrightnessSchedule) != BrightnessScheduleSize {
		return 0, false
	}
	day := (int(at.Weekday()) + 6) % 7 // Go starts on Sunday; the UI starts Monday.
	slot := (at.Hour()*60 + at.Minute()) / 30
	percent := c.BrightnessSchedule[slot*7+day]
	return percent, percent >= 0 && percent <= 100
}

// Palette returns the configured dither palette, falling back to the default
// when it is unset or contains no usable colours.
func (c Config) Palette() []string { return c.PaletteOr(nil) }

// PaletteOr is Palette with the panel's own colours as the fallback. The
// backend passes the detected device's palette so a greyscale reMarkable is not
// dithered towards colours it cannot show.
func (c Config) PaletteOr(panel []string) []string {
	if len(c.DitherPalette) > 0 {
		return c.DitherPalette
	}
	if len(panel) > 0 {
		return panel
	}
	return DefaultDitherPalette
}

func (c *Config) Normalize() error {
	c.ServerURL = strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	if c.ServerURL != "" {
		if err := ValidateRemoteURL(c.ServerURL, c.AllowInsecureHTTP); err != nil {
			return fmt.Errorf("server URL: %w", err)
		}
		u, _ := url.Parse(c.ServerURL)
		if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("server URL must be an origin such as http://192.168.1.4:8765, without a path")
		}
	}
	c.DeviceID = strings.ToLower(strings.TrimSpace(c.DeviceID))
	if c.DeviceID != "" && !DeviceIDPattern.MatchString(c.DeviceID) {
		return errors.New("device id must be 2 to 32 characters: lowercase letters, digits, _ or -, starting with a letter")
	}
	c.DeviceName = strings.TrimSpace(c.DeviceName)
	if len(c.DeviceName) > 64 {
		c.DeviceName = c.DeviceName[:64]
	}
	// Changing the server URL invalidates the token: it belongs to the other
	// server, and sending it elsewhere would be a credential leak.
	if c.PairedServerURL != "" && c.PairedServerURL != c.ServerURL {
		c.DeviceToken = ""
		c.PairedKind = ""
		c.PairedServerURL = ""
	}
	switch c.PowerMode {
	case PowerAuto, PowerSleep, PowerAwake:
	default:
		c.PowerMode = PowerAuto
	}
	if c.ChargingAwakeHours < 0 || c.ChargingAwakeHours > 168 {
		c.ChargingAwakeHours = 4
	}
	if c.SuspendGraceSeconds < 5 {
		c.SuspendGraceSeconds = 5
	}
	if c.SuspendGraceSeconds > 600 {
		c.SuspendGraceSeconds = 600
	}
	if c.WakeLeadSeconds < 0 {
		c.WakeLeadSeconds = 0
	}
	if c.WakeLeadSeconds > 120 {
		c.WakeLeadSeconds = 120
	}
	if c.MinimumRefreshSeconds < 30 {
		c.MinimumRefreshSeconds = 30
	}
	if c.MinimumRefreshSeconds > 86400 {
		c.MinimumRefreshSeconds = 86400
	}
	if c.BrightnessPercent < 0 {
		c.BrightnessPercent = 0
	}
	if c.BrightnessPercent > 100 {
		c.BrightnessPercent = 100
	}
	if len(c.BrightnessSchedule) > 0 {
		normalized := make([]int, BrightnessScheduleSize)
		for i := range normalized {
			normalized[i] = -1
		}
		copy(normalized, c.BrightnessSchedule)
		for i, percent := range normalized {
			if percent < -1 {
				normalized[i] = -1
			} else if percent > 100 {
				normalized[i] = 100
			}
		}
		c.BrightnessSchedule = normalized
	} else {
		c.BrightnessScheduleEnabled = false
	}
	if c.UseSystemBrightness {
		c.BrightnessScheduleEnabled = false
	}
	if c.HistoryLimit < 5 || c.HistoryLimit > 200 {
		c.HistoryLimit = 30
	}
	switch c.FitMode {
	case "fit", "fill", "stretch":
	default:
		c.FitMode = "fit"
	}
	switch c.Orientation {
	case "auto", "portrait", "landscape":
	default:
		c.Orientation = "auto"
	}
	switch c.Dither {
	case "off", "auto":
	default:
		c.Dither = "off"
	}
	switch c.LoggingLevel {
	case "info", "debug", "warning":
	default:
		c.LoggingLevel = "info"
	}
	if c.BatterySaverPercent < 0 || c.BatterySaverPercent > 90 {
		c.BatterySaverPercent = 0
	}
	for _, value := range c.DitherPalette {
		if _, _, _, err := ParseHexColor(value); err != nil {
			return fmt.Errorf("dither palette: %w", err)
		}
	}
	return nil
}

// ParseHexColor accepts #rgb or #rrggbb and returns the 8-bit components.
func ParseHexColor(value string) (r, g, b uint8, err error) {
	s := strings.TrimPrefix(strings.TrimSpace(value), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return 0, 0, 0, fmt.Errorf("%q is not a #rgb or #rrggbb colour", value)
	}
	n, convErr := strconv.ParseUint(s, 16, 32)
	if convErr != nil {
		return 0, 0, 0, fmt.Errorf("%q is not a #rgb or #rrggbb colour", value)
	}
	return uint8(n >> 16), uint8(n >> 8), uint8(n), nil
}

// ValidateRemoteURL applies the transport policy shared by API and frame
// requests. HTTPS is always accepted. Plain HTTP is accepted for hosts on the
// local network, which is where a self-hosted Tesserae normally lives and
// where it serves HTTP by default; a public host over HTTP is refused unless
// the owner has explicitly allowed it.
func ValidateRemoteURL(value string, allowInsecure bool) error {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || !u.IsAbs() || u.Hostname() == "" {
		return errors.New("URL is invalid")
	}
	if u.User != nil {
		return errors.New("embedded usernames or passwords are not allowed")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecure || IsLocalHost(u.Hostname()) {
			return nil
		}
		return errors.New("plain HTTP is only allowed for servers on your local network; use HTTPS for a public host, or turn on \"Allow HTTP to any host\"")
	}
	return errors.New("only http and https URLs are supported")
}

// IsLocalHost reports whether host names something on the local network: a
// loopback, private or link-local address, or a local-only name.
func IsLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	if !strings.Contains(host, ".") {
		// A bare hostname resolves through the LAN's own resolver.
		return true
	}
	for _, suffix := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func Load(path string) (Config, error) {
	c := Defaults()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return Defaults(), fmt.Errorf("parse config: %w", err)
	}
	return c, c.Normalize()
}

func Save(path string, c Config) error {
	if err := c.Normalize(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return os.Chmod(path, 0600)
}

// Redacted masks the device token for the frontend and diagnostics.
func Redacted(c Config) Config {
	if c.DeviceToken != "" {
		c.DeviceToken = "********"
	}
	return c
}
