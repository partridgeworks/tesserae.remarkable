package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tesserae-remarkable/backend/internal/config"
	"tesserae-remarkable/backend/internal/dither"
	"tesserae-remarkable/backend/internal/sysinfo"
)

func readBatteryPercent() int   { return sysinfo.ReadBattery().Percent }
func readBatteryStatus() string { return sysinfo.ReadBattery().Status }

func (a *app) brightnessScheduler() {
	timer := time.NewTimer(untilNextBrightnessSlot(time.Now()))
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			if err := a.applyConfiguredBrightness(time.Now()); err != nil {
				log.Printf("scheduled brightness could not be applied: %v", err)
			} else {
				a.sendState()
			}
			timer.Reset(untilNextBrightnessSlot(time.Now()))
		case <-a.brightnessScheduleChanged:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(untilNextBrightnessSlot(time.Now()))
		case <-a.ctx.Done():
			return
		}
	}
}

func untilNextBrightnessSlot(now time.Time) time.Duration {
	next := now.Truncate(30 * time.Minute).Add(30 * time.Minute)
	return next.Sub(now)
}

func (a *app) signalBrightnessScheduleChanged() {
	select {
	case a.brightnessScheduleChanged <- struct{}{}:
	default:
	}
}

func (a *app) applyConfiguredBrightness(at time.Time) error {
	if a.light == nil {
		return nil
	}
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if cfg.UseSystemBrightness {
		return nil
	}
	percent := cfg.BrightnessPercent
	if scheduled, ok := cfg.ScheduledBrightness(at); ok {
		percent = scheduled
	}
	if a.light.Percent() == percent {
		return nil
	}
	return a.light.SetPercent(percent)
}

func (a *app) record(action string, ok bool, detail string) {
	h := historyEntry{At: time.Now().UTC(), Action: action, OK: ok, Detail: detail}
	a.mu.Lock()
	a.history = append([]historyEntry{h}, a.history...)
	limit := a.cfg.HistoryLimit
	if len(a.history) > limit {
		a.history = a.history[:limit]
	}
	copyH := append([]historyEntry(nil), a.history...)
	a.mu.Unlock()
	atomicJSON(a.historyPath, copyH, 0600)
	a.sendHistory()
}
func (a *app) loadHistory() {
	b, err := os.ReadFile(a.historyPath)
	if err == nil {
		_ = json.Unmarshal(b, &a.history)
	}
}
func (a *app) sendHistory() {
	a.mu.RLock()
	// Preserve an empty JSON array. A nil slice serializes as null, which is not
	// a valid model payload for the QML history view on first launch.
	h := append([]historyEntry{}, a.history...)
	a.mu.RUnlock()
	a.send(msgHistory, mustJSON(h))
}

// updateWatcher polls the release feed only while the owner has opted in. The
// checker caches for a day, so the six-hour tick simply notices a setting change
// without waiting for a restart.
func (a *app) updateWatcher() {
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	a.checkForUpdate()
	for {
		select {
		case <-ticker.C:
			a.checkForUpdate()
		case <-a.ctx.Done():
			return
		}
	}
}

func (a *app) checkForUpdate() {
	a.mu.RLock()
	enabled := a.cfg.UpdateCheck
	a.mu.RUnlock()
	if !enabled || a.updates == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	result, err := a.updates.Check(ctx, version, time.Now().UTC())
	if err != nil {
		log.Printf("update check failed: %v", safeError(err))
		return
	}
	a.mu.Lock()
	a.updateResult = result
	a.mu.Unlock()
	a.sendState()
}

func (a *app) batterySampler() {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			a.recordBatterySample(false)
		case <-a.ctx.Done():
			return
		}
	}
}

func (a *app) startBatteryTest() {
	percent := readBatteryPercent()
	if percent < 0 {
		a.sendError("Battery test could not start", errors.New("battery percentage is unavailable"))
		return
	}
	a.batteryMu.Lock()
	err := a.batteryTest.Start(time.Now().UTC(), percent)
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	if err != nil {
		a.sendError("Battery test could not start", err)
		return
	}
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
	a.sendStatus("Battery test started · unplug the charger for a useful estimate")
}

func (a *app) stopBatteryTest() {
	a.batteryMu.Lock()
	if !a.batteryTest.Active {
		a.batteryMu.Unlock()
		return
	}
	a.batteryTest.StopWithStatus(time.Now().UTC(), readBatteryPercent(), readBatteryStatus())
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
	a.sendStatus("Battery test stopped")
}

func (a *app) resetBatteryTest() {
	a.batteryMu.Lock()
	a.batteryTest.Reset()
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
	a.sendStatus("Battery test data reset")
}

func (a *app) recordBatterySample(force bool) {
	percent := readBatteryPercent()
	a.batteryMu.Lock()
	if !a.batteryTest.Active {
		a.batteryMu.Unlock()
		return
	}
	a.batteryTest.AddSampleWithStatus(time.Now().UTC(), percent, force, readBatteryStatus())
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
}

func (a *app) recordBatteryRefresh() {
	percent := readBatteryPercent()
	a.batteryMu.Lock()
	if !a.batteryTest.Active {
		a.batteryMu.Unlock()
		return
	}
	a.batteryTest.Refreshes++
	a.batteryTest.AddSampleWithStatus(time.Now().UTC(), percent, false, readBatteryStatus())
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
}

func (a *app) recordBatteryWake() {
	percent := readBatteryPercent()
	a.batteryMu.Lock()
	if !a.batteryTest.Active {
		a.batteryMu.Unlock()
		return
	}
	a.batteryTest.Wakes++
	a.batteryTest.AddSampleWithStatus(time.Now().UTC(), percent, false, readBatteryStatus())
	state := a.batteryTest.Clone()
	a.batteryMu.Unlock()
	atomicJSON(a.batteryPath, state, 0600)
	a.sendBatteryTest()
}

func (a *app) sendBatteryTest() {
	a.batteryMu.Lock()
	snapshot := a.batteryTest.Snapshot(time.Now().UTC(), readBatteryStatus())
	a.batteryMu.Unlock()
	a.send(msgBatteryTest, mustJSON(snapshot))
}

func (a *app) startBrightnessGuard() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	script := filepath.Join(filepath.Dir(filepath.Dir(exe)), "scripts", "brightness_guard.sh")
	if _, err := os.Stat(script); err != nil {
		return
	}
	disarm := filepath.Join(a.dataDir, fmt.Sprintf("guard-%d.disarm", os.Getpid()))
	_ = os.Remove(disarm)
	a.guardDisarm = disarm
	cmd := exec.Command("/bin/sh", script, strconv.Itoa(os.Getpid()), a.light.Path, strconv.Itoa(a.light.Original), disarm)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		log.Printf("brightness guard failed: %v", err)
		a.guardDisarm = ""
		return
	}
	_ = cmd.Process.Release()
}

func (a *app) renderedView(source string, cfg config.Config) (string, error) {
	f, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer f.Close()
	decoded, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}

	var src image.Image = decoded
	suffix := ""
	if cfg.Dither == "auto" {
		palette, paletteErr := dither.NewPalette(cfg.PaletteOr(a.panel.Palette()), config.ParseHexColor)
		if paletteErr != nil {
			log.Printf("dither palette unusable: %v", paletteErr)
		} else if dither.Needed(src, palette) {
			src = dither.Apply(src, palette)
			suffix += "-d"
		}
	}
	if cfg.Invert {
		src = invertImage(src)
		suffix += "-i"
	}
	if suffix == "" {
		return source, nil
	}

	// Derive the render name from its source and the transforms applied. QML's
	// Image ignores a source assignment that does not change the URL, so a
	// single fixed filename would freeze the dashboard on the first render and
	// make Previous a no-op.
	final := filepath.Join(a.dataDir, renderName(source, suffix))
	tmp, err := os.CreateTemp(a.dataDir, ".invert-*.tmp")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := png.Encode(tmp, src); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(name, final); err != nil {
		return "", err
	}
	pruneInverted(a.dataDir, 3)
	return final, nil
}

func invertImage(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			dst.SetNRGBA(x, y, color.NRGBA{R: 255 - c.R, G: 255 - c.G, B: 255 - c.B, A: c.A})
		}
	}
	return dst
}

func renderName(source, suffix string) string {
	base := filepath.Base(source)
	return "inverted-" + strings.TrimSuffix(base, filepath.Ext(base)) + suffix + ".png"
}

// pruneInverted keeps the newest renders so that toggling between the current
// and previous screen does not re-encode every time, and drops the rest.
func pruneInverted(dir string, keep int) {
	// "inverted.png" is the pre-2.1 fixed name and is always removed.
	_ = os.Remove(filepath.Join(dir, "inverted.png"))
	matches, _ := filepath.Glob(filepath.Join(dir, "inverted-*.png"))
	if len(matches) <= keep {
		return
	}
	type rendered struct {
		path string
		at   time.Time
	}
	var all []rendered
	for _, p := range matches {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		all = append(all, rendered{path: p, at: st.ModTime()})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	for _, old := range all[min(keep, len(all)):] {
		_ = os.Remove(old.path)
	}
}

// urlPattern matches the absolute URLs that net/http embeds in *url.Error.
var urlPattern = regexp.MustCompile(`https?://[^\s"']+`)

func safeError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if i := strings.Index(strings.ToLower(s), "bearer "); i >= 0 {
		s = s[:i] + "credentials redacted"
	}
	return urlPattern.ReplaceAllStringFunc(s, func(match string) string {
		u, parseErr := url.Parse(match)
		if parseErr != nil || u.Host == "" {
			return "[redacted URL]"
		}
		if u.RawQuery == "" && u.User == nil && u.Fragment == "" {
			return match
		}
		return u.Scheme + "://" + u.Host + u.EscapedPath() + " [query redacted]"
	})
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}
func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

func atomicJSON(path string, v any, mode os.FileMode) {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	f, e := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if e != nil {
		return
	}
	n := f.Name()
	defer os.Remove(n)
	_ = f.Chmod(mode)
	_, _ = f.Write(append(b, '\n'))
	_ = f.Sync()
	_ = f.Close()
	_ = os.Rename(n, path)
}
func rotateLog(path string, max int64) {
	if st, e := os.Stat(path); e == nil && st.Size() > max {
		_ = os.Rename(path, path+".1")
	}
}

func cleanupTemps(dirs ...string) {
	// Inverted renders are regenerated on demand, so nothing carries over a
	// restart; dropping them reclaims space when inversion is turned off.
	patterns := []string{".download-*.tmp", ".index-*.tmp", ".config-*.tmp", ".invert-*.tmp", ".tmp-*", "inverted.png", "inverted-*.png"}
	for _, dir := range dirs {
		for _, pattern := range patterns {
			matches, _ := filepath.Glob(filepath.Join(dir, pattern))
			for _, path := range matches {
				_ = os.Remove(path)
			}
		}
	}
}

func acquireLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		b, _ := os.ReadFile(path)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid > 0 {
			if p, e := os.FindProcess(pid); e == nil && p.Signal(syscall.Signal(0)) == nil {
				return nil, fmt.Errorf("Tesserae backend is already running as PID %d", pid)
			}
		}
		_ = os.Remove(path)
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	}
	if err != nil {
		return nil, err
	}
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	_ = f.Close()
	return func() { _ = os.Remove(path) }, nil
}

func selfCheck(dir string) error {
	type manifest struct {
		Name                     string `json:"name"`
		ID                       string `json:"id"`
		Entry                    string `json:"entry"`
		LoadsBackend             bool   `json:"loadsBackend"`
		CanHaveMultipleFrontends bool   `json:"canHaveMultipleFrontends"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("manifest JSON: %w", err)
	}
	if m.Name != "Tesserae" || m.ID != "tesserae.remarkable" || m.Entry != "/ui/Tesserae.qml" || !m.LoadsBackend || m.CanHaveMultipleFrontends {
		return fmt.Errorf("manifest fields are invalid")
	}
	rcc, err := os.ReadFile(filepath.Join(dir, "resources.rcc"))
	if err != nil {
		return fmt.Errorf("resources: %w", err)
	}
	if len(rcc) < 16 || string(rcc[:4]) != "qres" {
		return fmt.Errorf("resources.rcc is not a Qt binary resource")
	}
	iconFile, err := os.Open(filepath.Join(dir, "icon.png"))
	if err != nil {
		return fmt.Errorf("icon: %w", err)
	}
	defer iconFile.Close()
	cfg, format, err := image.DecodeConfig(iconFile)
	if err != nil || format != "png" || cfg.Width < 64 || cfg.Height < 64 {
		return fmt.Errorf("icon.png is invalid")
	}
	entry, err := os.Stat(filepath.Join(dir, "backend", "entry"))
	if err != nil {
		return fmt.Errorf("backend: %w", err)
	}
	if entry.Mode()&0111 == 0 {
		return fmt.Errorf("backend entry is not executable")
	}
	return nil
}
