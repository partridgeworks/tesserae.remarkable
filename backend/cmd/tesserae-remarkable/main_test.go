package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tesserae-remarkable/backend/internal/config"
	"tesserae-remarkable/backend/internal/device"
	"tesserae-remarkable/backend/internal/sysinfo"
	"tesserae-remarkable/backend/internal/tesserae"
)

func TestUntilNextBrightnessSlot(t *testing.T) {
	at := time.Date(2026, 8, 3, 8, 12, 30, 0, time.Local)
	if got, want := untilNextBrightnessSlot(at), 17*time.Minute+30*time.Second; got != want {
		t.Fatalf("untilNextBrightnessSlot() = %v, want %v", got, want)
	}
}

// QML's Image ignores a source assignment that repeats the current URL, so
// every distinct cached screen must render to a distinct path.
func TestRenderedViewPathTracksItsSource(t *testing.T) {
	a := &app{dataDir: t.TempDir()}
	cfg := config.Defaults()
	cfg.Invert = true
	first := writeTestScreen(t, a.dataDir, "screen-1000.png")
	second := writeTestScreen(t, a.dataDir, "screen-2000.png")
	firstRender, err := a.renderedView(first, cfg)
	if err != nil {
		t.Fatal(err)
	}
	secondRender, err := a.renderedView(second, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if firstRender == secondRender {
		t.Fatalf("both screens rendered to %s; the dashboard would never reload", firstRender)
	}
	repeat, err := a.renderedView(first, cfg)
	if err != nil || repeat != firstRender {
		t.Fatalf("re-rendering produced %s (%v), want %s", repeat, err, firstRender)
	}
}

func TestRenderedViewReturnsSourceWhenNothingApplies(t *testing.T) {
	a := &app{dataDir: t.TempDir()}
	source := writeTestScreen(t, a.dataDir, "screen-3000.png")
	got, err := a.renderedView(source, config.Defaults())
	if err != nil || got != source {
		t.Fatalf("render = %s (%v), want the untouched source", got, err)
	}
}

func TestRenderedViewNamesEncodeTheTransforms(t *testing.T) {
	a := &app{dataDir: t.TempDir()}
	source := writeGradientScreen(t, a.dataDir, "screen-4000.png")
	inverted := config.Defaults()
	inverted.Invert = true
	dithered := config.Defaults()
	dithered.Dither = "auto"
	both := config.Defaults()
	both.Invert, both.Dither = true, "auto"
	seen := map[string]string{}
	for name, cfg := range map[string]config.Config{"invert": inverted, "dither": dithered, "both": both} {
		path, err := a.renderedView(source, cfg)
		if err != nil {
			t.Fatalf("%s render: %v", name, err)
		}
		if previous, clash := seen[path]; clash {
			t.Fatalf("%s and %s both rendered to %s", name, previous, path)
		}
		seen[path] = name
	}
}

func TestBatterySavingRespectsChargingAndThreshold(t *testing.T) {
	a := &app{}
	cfg := config.Defaults()
	low := sysinfo.Battery{Percent: 10, Status: "Discharging", Available: true}
	if !a.batterySaving(cfg, low) {
		t.Fatal("battery saver should engage at 10% on battery")
	}
	if a.batterySaving(cfg, sysinfo.Battery{Percent: 10, Status: "Charging", Available: true}) {
		t.Fatal("battery saver must not engage while charging")
	}
	cfg.BatterySaverPercent = 0
	if a.batterySaving(cfg, low) {
		t.Fatal("battery saver engaged while disabled")
	}
}

func TestPowerPlanFollowsModeAndCharger(t *testing.T) {
	a := &app{}
	cfg := config.Defaults()
	onBattery := sysinfo.Battery{Percent: 50, Status: "Discharging", Available: true}
	charging := sysinfo.Battery{Percent: 50, Status: "Charging", Available: true}
	if sleep, _ := a.powerPlan(cfg, onBattery); !sleep {
		t.Fatal("auto mode should sleep on battery")
	}
	if sleep, _ := a.powerPlan(cfg, charging); sleep {
		t.Fatal("auto mode should stay awake while charging")
	}
	a.state.ChargingSince = time.Now().Add(-5 * time.Hour)
	if sleep, _ := a.powerPlan(cfg, charging); !sleep {
		t.Fatal("auto mode should sleep after the charging-awake limit")
	}
	cfg.PowerMode = config.PowerAwake
	if sleep, _ := a.powerPlan(cfg, onBattery); sleep {
		t.Fatal("awake mode never sleeps")
	}
	cfg.PowerMode = config.PowerSleep
	if sleep, _ := a.powerPlan(cfg, charging); !sleep {
		t.Fatal("sleep mode always sleeps")
	}
}

func TestPlannedIntervalAppliesFloorsOnlyWhenSleeping(t *testing.T) {
	a := &app{}
	cfg := config.Defaults()
	battery := sysinfo.Battery{Percent: 80, Status: "Discharging", Available: true}
	status := tesserae.StatusResponse{NextPollS: 15}
	if got := a.plannedInterval(cfg, status, true, battery); got != 60*time.Second {
		t.Fatalf("sleeping interval should be floored to 60s, got %v", got)
	}
	if got := a.plannedInterval(cfg, status, false, battery); got != 15*time.Second {
		t.Fatalf("awake interval should follow the server, got %v", got)
	}
	battery.Percent = 10
	if got := a.plannedInterval(cfg, tesserae.StatusResponse{NextPollS: 900}, true, battery); got != 60*time.Minute {
		t.Fatalf("battery saver should stretch 15m to 60m, got %v", got)
	}
	if got := a.plannedInterval(cfg, tesserae.StatusResponse{}, true, sysinfo.Battery{Percent: 80}); got != defaultPoll {
		t.Fatalf("missing next_poll_s should fall back to %v, got %v", defaultPoll, got)
	}
	wake := time.Now().Add(5 * time.Minute).Unix()
	if got := a.plannedInterval(cfg, tesserae.StatusResponse{NextPollS: 900, WakeAt: wake}, true, sysinfo.Battery{Percent: 80}); got > 5*time.Minute+time.Second || got < 4*time.Minute+50*time.Second {
		t.Fatalf("wake_at should win over next_poll_s, got %v", got)
	}
}

func TestPruneInvertedKeepsNewestRenders(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for i := range 5 {
		p := filepath.Join(dir, fmt.Sprintf("inverted-screen-%d.png", i))
		if err := os.WriteFile(p, []byte("render"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, time.Unix(int64(1000+i), 0), time.Unix(int64(1000+i), 0)); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	pruneInverted(dir, 2)
	for i, p := range paths {
		_, err := os.Stat(p)
		if i >= 3 && err != nil {
			t.Fatalf("newest render %s was pruned: %v", p, err)
		}
		if i < 3 && err == nil {
			t.Fatalf("stale render %s survived pruning", p)
		}
	}
}

func TestSafeErrorRedactsSignedURLs(t *testing.T) {
	signed := errors.New(`Get "http://192.168.1.4:8765/renders/abc.png?sig=deadbeef&exp=1": dial tcp: i/o timeout`)
	got := safeError(signed)
	if strings.Contains(got, "deadbeef") || !strings.Contains(got, "192.168.1.4:8765") {
		t.Fatalf("safeError: %s", got)
	}
	plain := errors.New(`Get "http://192.168.1.4:8765/api/v1/device/x/frame": connection refused`)
	if got := safeError(plain); !strings.Contains(got, "/api/v1/device/x/frame") {
		t.Fatalf("safeError mangled a URL without secrets: %s", got)
	}
}

func writeGradientScreen(t *testing.T, dir, name string) string {
	t.Helper()
	var encoded bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 10), G: uint8(y * 10), B: 120, A: 255})
		}
	}
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeTestScreen(t *testing.T, dir, name string) string {
	t.Helper()
	var encoded bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The self-check must accept the manifest that ships in app/, otherwise every
// deploy is refused on the tablet.
func TestSelfCheckAcceptsTheShippedManifest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"manifest.json", "icon.png"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "app", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "resources.rcc"), append([]byte("qres"), make([]byte, 32)...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backend", "entry"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := selfCheck(dir); err != nil {
		t.Fatalf("self-check rejected the shipped bundle layout: %v", err)
	}
}

func TestRendererMismatchFlagsForeignRenderers(t *testing.T) {
	rm2 := device.Identify("reMarkable 2.0")
	if msg := rendererMismatch(rm2, "esp32_gray_bin__rm"); msg != "" {
		t.Fatalf("gray renderer is expected on the rM2: %s", msg)
	}
	if msg := rendererMismatch(rm2, "esp32_bin__rm"); msg != "" {
		t.Fatalf("the fallback kind's renderer must not warn: %s", msg)
	}
	if msg := rendererMismatch(rm2, "trmnl_png__trmnl_abc"); !strings.Contains(msg, "trmnl_png") || !strings.Contains(msg, "Forget pairing") {
		t.Fatalf("a TRMNL renderer should be explained: %s", msg)
	}
	if msg := rendererMismatch(rm2, ""); msg != "" {
		t.Fatalf("no renderer, no warning: %s", msg)
	}
}

func TestClockJumpedIgnoresMonotonicTime(t *testing.T) {
	last := time.Now()
	// Simulate a suspend: the wall clock moved half a minute, the monotonic
	// reading (which time.Sub would prefer) barely did.
	now := last.Add(2 * time.Second)
	now = time.Unix(0, now.UnixNano()+30*int64(time.Second))
	if jumped, gap := clockJumped(last, now, 2*time.Second); !jumped || gap < 30*time.Second {
		t.Fatalf("a 32 s wall-clock gap must count as a resume: %v %v", jumped, gap)
	}
	if jumped, _ := clockJumped(last, last.Add(2*time.Second), 2*time.Second); jumped {
		t.Fatal("a normal tick is not a resume")
	}
}
