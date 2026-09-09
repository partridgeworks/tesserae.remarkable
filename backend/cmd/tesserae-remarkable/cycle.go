package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"tesserae-remarkable/backend/internal/cache"
	"tesserae-remarkable/backend/internal/config"
	"tesserae-remarkable/backend/internal/device"
	"tesserae-remarkable/backend/internal/frame"
	"tesserae-remarkable/backend/internal/power"
	"tesserae-remarkable/backend/internal/sysinfo"
	"tesserae-remarkable/backend/internal/tesserae"
)

const (
	maxFrameBytes    = 25 << 20
	defaultPoll      = 15 * time.Minute
	pairingPoll      = 30 * time.Second
	minAwakePoll     = 5 * time.Second
	networkWait      = 40 * time.Second
	startupNoSuspend = 45 * time.Second
)

// scheduler runs one refresh cycle at a time: on demand from the frontend,
// when the timer fires, or when a wake is detected.
func (a *app) scheduler() {
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	rearm := func() {
		a.mu.RLock()
		next := a.nextRefresh
		a.mu.RUnlock()
		if next.IsZero() {
			return
		}
		d := time.Until(next)
		if d < 0 {
			d = 0
		}
		resetTimer(timer, d)
	}
	for {
		select {
		case t := <-a.triggers:
			a.runCycle(t)
			rearm()
		case <-timer.C:
			a.runCycle(trigger{reason: "scheduled"})
			rearm()
		case <-a.scheduleSignal:
			rearm()
		case <-a.ctx.Done():
			return
		}
	}
}

func (a *app) signalSchedule() {
	select {
	case a.scheduleSignal <- struct{}{}:
	default:
	}
}

// clockWatcher notices a resume from suspend. Go timers count monotonic time,
// which stands still while the tablet sleeps, so a wall-clock jump is the
// signal that the RTC alarm fired and the schedule must be re-evaluated.
func (a *app) clockWatcher() {
	const tick = 2 * time.Second
	last := time.Now()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			now := time.Now()
			if jumped, gap := clockJumped(last, now, tick); jumped {
				log.Printf("clock jumped %s: tablet resumed", gap.Round(time.Second))
				a.onResume("wake")
			}
			last = now
		case <-a.ctx.Done():
			return
		}
	}
}

// clockJumped compares two readings on the wall clock. time.Sub would use the
// monotonic reading both carry, and that clock does not run while the tablet
// is suspended, so it would report the tick as if nothing had happened.
func clockJumped(last, now time.Time, tick time.Duration) (bool, time.Duration) {
	gap := time.Duration(now.UnixNano() - last.UnixNano())
	return gap > tick+5*time.Second, gap
}

// onResume runs after the tablet wakes. A wake within the lead time of the
// scheduled refresh runs it now; an earlier wake (the user pressed the
// button) leaves the schedule alone and only re-arms the timer.
func (a *app) onResume(reason string) {
	a.mu.Lock()
	a.activityAt = wallNow()
	next := a.nextRefresh
	lead := time.Duration(a.cfg.WakeLeadSeconds) * time.Second
	a.mu.Unlock()
	if next.IsZero() || time.Until(next) <= lead+5*time.Second {
		a.queue(trigger{reason: reason})
		return
	}
	a.signalSchedule()
	a.signalSuspender()
}

func (a *app) runCycle(t trigger) {
	a.mu.Lock()
	if a.cycleRunning {
		a.mu.Unlock()
		return
	}
	a.cycleRunning = true
	cfg := a.cfg
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.cycleRunning = false
		a.mu.Unlock()
	}()

	if cfg.ServerURL == "" {
		a.setPhase("unconfigured", "")
		a.sendStatus("Open Settings (tap the top-right corner) and enter your Tesserae server address")
		a.clearSchedule()
		a.sendState()
		return
	}
	if !a.waitForServer(cfg.ServerURL) {
		a.failCycle(t, errors.New("the server is unreachable (is Wi-Fi connected?)"))
		return
	}
	if !cfg.Paired() {
		a.pairingStep(cfg)
		return
	}
	a.refreshCycle(t, cfg)
}

// waitForServer blocks briefly until the server's port answers. After a
// resume the Wi-Fi association takes a few seconds, and the first poll
// should not be wasted on that window.
func (a *app) waitForServer(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	deadline := time.Now().Add(networkWait)
	for attempt := 0; ; attempt++ {
		conn, err := net.DialTimeout("tcp", host, 3*time.Second)
		if err == nil {
			_ = conn.Close()
			if attempt > 0 {
				log.Printf("server reachable after %d attempts", attempt+1)
			}
			return true
		}
		if time.Now().After(deadline) || a.ctx.Err() != nil {
			log.Printf("server unreachable: %v", err)
			return false
		}
		if attempt == 0 {
			a.sendStatus("Waiting for the network…")
		}
		select {
		case <-time.After(2 * time.Second):
		case <-a.ctx.Done():
			return false
		}
	}
}

func (a *app) identity(cfg config.Config, kind string) tesserae.Identity {
	rotation := 0
	format := "png"
	if !a.panel.Color {
		format = "bin"
	}
	return tesserae.Identity{
		DeviceID: cfg.DeviceID, Kind: kind, PanelW: a.panel.Width, PanelH: a.panel.Height,
		Rotation: &rotation, Gamut: a.panel.Gamut, Name: cfg.DeviceName, FWVersion: version,
		MAC: a.mac, Format: format,
	}
}

// pairingStep announces the device and, if the admin has registered it (or
// the MAC is already known), stores the token and continues with a refresh.
func (a *app) pairingStep(cfg config.Config) {
	if cfg.DeviceID == "" {
		cfg.DeviceID = a.panel.DefaultDeviceID(a.mac)
	}
	if cfg.DeviceName == "" {
		cfg.DeviceName = a.panel.Name
	}
	if a.mac == "" {
		a.setPhase("discovering", "no Wi-Fi MAC address found; Tesserae needs one to pair")
		a.sendStatus("Pairing needs a Wi-Fi MAC address, which this tablet did not report")
		a.sendState()
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	kind := a.panel.Kind
	fallback := false
	probe, err := a.client.ProbeKind(ctx, cfg.ServerURL, a.identity(cfg, kind))
	if err != nil && probe == tesserae.KindUnknown {
		log.Printf("kind probe inconclusive: %v", err)
	}
	if probe == tesserae.KindMissing {
		kind = device.FallbackKind
		fallback = true
		log.Printf("server has no %q kind; pairing as %s", a.panel.Kind, kind)
	}
	a.setPhase("discovering", "")
	a.sendStatus("Pairing… open Tesserae → Settings → Devices and click Register")
	result, err := a.client.Discover(ctx, cfg.ServerURL, a.identity(cfg, kind))
	a.mu.Lock()
	a.state.LastDiscover = time.Now()
	a.state.KindFallback = fallback
	a.mu.Unlock()
	if err != nil {
		a.setPhase("discovering", safeError(err))
		a.record("pair", false, safeError(err))
		a.sendError("Pairing failed", err)
		wait := tesserae.RetryAfter(err)
		if wait <= 0 {
			wait = pairingPoll
		}
		a.scheduleNext(wait, false, "pairing")
		return
	}
	if !result.Registered {
		msg := "Waiting for you to click Register in Tesserae (Settings → Devices → Discovered)"
		a.setPhase("discovering", "")
		a.sendStatus(msg)
		a.scheduleNext(result.RetryAfter(), false, "pairing")
		a.sendState()
		return
	}
	a.completePairing(cfg, kind, fallback, result)
}

func (a *app) completePairing(cfg config.Config, kind string, fallback bool, result tesserae.PairResult) {
	a.mu.Lock()
	a.cfg.DeviceToken = result.DeviceToken
	a.cfg.PairedServerURL = cfg.ServerURL
	a.cfg.PairedKind = kind
	if cfg.DeviceID == "" || result.DeviceID != "" {
		a.cfg.DeviceID = result.DeviceID
	}
	if a.cfg.DeviceName == "" {
		a.cfg.DeviceName = cfg.DeviceName
	}
	saved := a.cfg
	a.state.Phase = "paired"
	a.state.PairingError = ""
	a.state.KindFallback = fallback
	if result.Config != nil {
		a.state.ServerConfig = result.Config
	}
	a.mu.Unlock()
	if err := config.Save(a.configPath, saved); err != nil {
		a.sendError("Could not save the device token", err)
		return
	}
	a.saveState()
	detail := "registered as " + saved.DeviceID + " (kind " + kind + ")"
	if result.DeviceIDChanged {
		detail += "; the server assigned a different id"
	}
	a.record("pair", true, detail)
	a.sendStatus("Paired with Tesserae as " + saved.DeviceID)
	a.sendState()
	a.refreshCycle(trigger{reason: "paired", dropETag: true}, saved)
}

// pairWithCode registers with a 6-digit code minted in Settings -> Devices.
func (a *app) pairWithCode(code string) {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if cfg.ServerURL == "" {
		a.sendError("Pairing failed", errors.New("enter the server address first"))
		return
	}
	if cfg.DeviceID == "" {
		cfg.DeviceID = a.panel.DefaultDeviceID(a.mac)
	}
	if cfg.DeviceName == "" {
		cfg.DeviceName = a.panel.Name
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	kind := a.panel.Kind
	fallback := false
	if probe, _ := a.client.ProbeKind(ctx, cfg.ServerURL, a.identity(cfg, kind)); probe == tesserae.KindMissing {
		kind, fallback = device.FallbackKind, true
	}
	a.sendStatus("Pairing with code…")
	result, err := a.client.Register(ctx, cfg.ServerURL, a.identity(cfg, kind), code)
	if err != nil {
		a.record("pair", false, safeError(err))
		a.sendError("Pairing with the code failed", err)
		a.send(msgTestResult, mustJSON(map[string]any{"ok": false, "message": "Pairing failed: " + safeError(err)}))
		return
	}
	a.send(msgTestResult, mustJSON(map[string]any{"ok": true, "message": "Paired"}))
	a.completePairing(cfg, kind, fallback, result)
}

func (a *app) setPhase(phase, pairingError string) {
	a.mu.Lock()
	a.state.Phase = phase
	a.state.PairingError = pairingError
	a.mu.Unlock()
	a.saveState()
}

// unpair drops a token the server no longer accepts and returns to
// discovery, where a MAC match hands the token back without admin action.
func (a *app) unpair(reason string) {
	a.mu.Lock()
	a.cfg.DeviceToken, a.cfg.PairedKind, a.cfg.PairedServerURL = "", "", ""
	cfg := a.cfg
	a.state.Phase = "discovering"
	a.state.PairingError = reason
	a.mu.Unlock()
	_ = config.Save(a.configPath, cfg)
	a.saveState()
	a.record("unpair", false, reason)
}

// powerPlan decides whether the tablet should sleep between refreshes right
// now and whether it may tell the server it can stay awake.
func (a *app) powerPlan(cfg config.Config, battery sysinfo.Battery) (sleep bool, reason string) {
	switch cfg.PowerMode {
	case config.PowerAwake:
		return false, "power mode: always awake"
	case config.PowerSleep:
		return true, "power mode: sleep between refreshes"
	}
	if !battery.Charging() {
		a.mu.Lock()
		a.state.ChargingSince = time.Time{}
		a.mu.Unlock()
		return true, "on battery"
	}
	a.mu.Lock()
	if a.state.ChargingSince.IsZero() {
		a.state.ChargingSince = time.Now()
	}
	since := a.state.ChargingSince
	a.mu.Unlock()
	if cfg.ChargingAwakeHours > 0 {
		limit := time.Duration(cfg.ChargingAwakeHours) * time.Hour
		if time.Since(since) > limit {
			return true, fmt.Sprintf("charging for more than %dh, sleeping between refreshes", cfg.ChargingAwakeHours)
		}
		return false, fmt.Sprintf("charging, staying awake for up to %dh", cfg.ChargingAwakeHours)
	}
	return false, "charging, staying awake"
}

func (a *app) batterySaving(cfg config.Config, battery sysinfo.Battery) bool {
	if cfg.BatterySaverPercent <= 0 || battery.Percent < 0 || battery.Percent > cfg.BatterySaverPercent {
		return false
	}
	return !battery.Charging()
}

func (a *app) heartbeat(cfg config.Config, battery sysinfo.Battery, canStayAwake bool) map[string]any {
	body := map[string]any{
		"mac": a.mac, "model": a.panel.Name, "fw_version": version,
		"panel_w": a.panel.Width, "panel_h": a.panel.Height,
		"can_stay_awake": canStayAwake,
	}
	if battery.Available {
		if battery.Percent >= 0 {
			body["battery_pct"] = battery.Percent
		}
		if mv := battery.Millivolts(); mv > 0 {
			body["battery_mv"] = mv
		}
		body["charging"] = battery.Charging()
	}
	if rssi := sysinfo.ReadRSSI(); rssi != 0 {
		body["rssi"] = rssi
	}
	if ip := sysinfo.ReadIP(); ip != "" {
		body["ip"] = ip
	}
	return body
}

func (a *app) refreshCycle(t trigger, cfg config.Config) {
	session := tesserae.Session{Base: cfg.ServerURL, DeviceID: cfg.DeviceID, Token: cfg.DeviceToken}
	battery := sysinfo.ReadBattery()
	sleep, powerReason := a.powerPlan(cfg, battery)
	a.mu.Lock()
	a.powerReason = powerReason
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(a.ctx, 3*time.Minute)
	defer cancel()

	// While paired under the stock fallback kind, keep announcing the real
	// one: the server heals the instance as soon as the catalog entry exists.
	a.mu.RLock()
	fallback := a.state.KindFallback
	a.mu.RUnlock()
	if fallback {
		if res, err := a.client.Discover(ctx, cfg.ServerURL, a.identity(cfg, a.panel.Kind)); err == nil && res.Registered {
			if probe, _ := a.client.ProbeKind(ctx, cfg.ServerURL, a.identity(cfg, a.panel.Kind)); probe == tesserae.KindExists {
				a.mu.Lock()
				a.state.KindFallback = false
				a.cfg.PairedKind = a.panel.Kind
				cfgNow := a.cfg
				a.mu.Unlock()
				_ = config.Save(a.configPath, cfgNow)
				a.record("kind", true, "server now knows "+a.panel.Kind+"; device moved to it")
				t.dropETag = true
			}
		}
	}

	a.sendStatus("Refreshing…")
	status, err := a.client.Status(ctx, session, a.heartbeat(cfg, battery, !sleep))
	if err != nil {
		if tesserae.IsAuthError(err) {
			a.unpair("the server rejected the device token; pairing again")
			a.sendError("Pairing lost", err)
			a.scheduleNext(pairingPoll, false, "re-pair")
			a.queue(trigger{reason: "re-pair"})
			return
		}
		a.failCycle(t, err)
		return
	}
	a.mu.Lock()
	a.state.ServerConfig = status.Config
	a.state.NextPollS = status.NextPollS
	a.state.WakeAt = status.WakeAt
	a.state.ServerTime = status.ServerTime
	a.state.LocalTime = status.LocalTime
	a.state.TZ = status.TZ
	a.state.Rotation = status.Rotation
	a.state.LastStatusAt = time.Now()
	a.mu.Unlock()

	etag := ""
	latest, hasLatest := a.cache.Latest()
	if hasLatest && !t.dropETag {
		etag = latest.RenderID
	}
	fr, err := a.client.Frame(ctx, session, etag, nil)
	if err != nil {
		if tesserae.IsAuthError(err) {
			a.unpair("the server rejected the device token; pairing again")
			a.sendError("Pairing lost", err)
			a.scheduleNext(pairingPoll, false, "re-pair")
			a.queue(trigger{reason: "re-pair"})
			return
		}
		a.failCycle(t, err)
		return
	}
	interval := a.plannedInterval(cfg, status, sleep, battery)
	switch fr.Status {
	case 304:
		if hasLatest {
			a.sendImage(latest, false)
			a.record(t.reason, true, "unchanged (304)")
		} else {
			// The cache was cleared but the server thinks we hold the frame.
			a.record(t.reason, false, "server says unchanged but nothing is cached; fetching latest")
			a.queue(trigger{reason: "refetch", dropETag: true})
		}
		a.mu.Lock()
		a.state.NoFrame = false
		a.mu.Unlock()
	case 204:
		a.mu.Lock()
		a.state.NoFrame = true
		a.mu.Unlock()
		a.record(t.reason, true, "no dashboard bound yet (204)")
	case 200:
		a.mu.Lock()
		a.state.NoFrame = false
		a.mu.Unlock()
		if err := a.paintFrame(ctx, t, fr.Envelope); err != nil {
			a.failCycle(t, err)
			return
		}
	}
	a.mu.Lock()
	a.backoff = 0
	a.failures = 0
	a.mu.Unlock()
	a.recordBatteryRefresh()
	a.saveState()
	a.scheduleNext(interval, sleep, "refresh")
	a.mu.RLock()
	next := a.nextRefresh
	noFrame := a.state.NoFrame
	a.mu.RUnlock()
	// Tell the server when we will really be back if the local floor or
	// battery saver stretched the interval; otherwise its own prediction
	// from next_poll_s is already right.
	if sleep && status.NextPollS > 0 && interval > time.Duration(status.NextPollS)*time.Second+30*time.Second {
		_, _ = a.client.Status(ctx, session, map[string]any{"sleep_until": next.Unix(), "next_sleep_s": int(time.Until(next).Seconds())})
	}
	switch {
	case noFrame:
		a.sendStatus("Paired · bind a dashboard to this device in Tesserae and press Send")
	case sleep:
		a.sendStatus(fmt.Sprintf("Up to date · sleeping until %s", next.Local().Format("15:04")))
	default:
		a.sendStatus(fmt.Sprintf("Up to date · next check in %s", humanDuration(time.Until(next))))
	}
	a.sendState()
}

// plannedInterval turns the server's schedule into the local one: the
// server decides the cadence, the client only applies its safety floors.
func (a *app) plannedInterval(cfg config.Config, status tesserae.StatusResponse, sleep bool, battery sysinfo.Battery) time.Duration {
	interval := time.Duration(status.NextPollS) * time.Second
	if status.WakeAt > 0 {
		if until := time.Until(time.Unix(status.WakeAt, 0)); until > 0 {
			interval = until
		}
	}
	if interval <= 0 {
		if d, ok := status.SleepInterval(); ok {
			interval = d
		} else {
			interval = defaultPoll
		}
	}
	if sleep {
		if floor := time.Duration(cfg.MinimumRefreshSeconds) * time.Second; interval < floor {
			interval = floor
		}
		if a.batterySaving(cfg, battery) {
			interval *= config.BatterySaverMultiplier
			if interval > config.BatterySaverMaxRefresh {
				interval = config.BatterySaverMaxRefresh
			}
		}
	} else if interval < minAwakePoll {
		interval = minAwakePoll
	}
	if interval > config.MaxRefresh {
		interval = config.MaxRefresh
	}
	return interval
}

func (a *app) paintFrame(ctx context.Context, t trigger, env tesserae.FrameEnvelope) error {
	payload, _, err := a.client.Download(ctx, env.URL, maxFrameBytes)
	if err != nil {
		return fmt.Errorf("frame download: %w", err)
	}
	w, h := env.NativeW, env.NativeH
	if w == 0 || h == 0 {
		w, h = env.PanelW, env.PanelH
	}
	entry := cache.Entry{ImageURL: env.URL, ImageName: env.RendererID, RenderID: env.RenderID, RendererID: env.RendererID, Format: env.Format, Width: w, Height: h}
	name := env.RenderID
	if name == "" {
		name = filepath.Base(strings.Split(env.URL, "?")[0])
	}
	var reader *bytes.Reader
	switch strings.ToLower(env.Format) {
	case "png", "jpg", "jpeg", "bmp", "":
		format, iw, ih, err := frame.ValidateImage(payload)
		if err != nil {
			return fmt.Errorf("frame %s: %w", env.RenderID, err)
		}
		entry.Format, entry.Width, entry.Height = format, iw, ih
		if filepath.Ext(name) == "" {
			name += "." + format
		}
		reader = bytes.NewReader(payload)
	case "bin":
		img, kind, err := frame.DecodeBin(payload, w, h, env.RendererID)
		if err != nil {
			return fmt.Errorf("frame %s: %w (check the device's panel size and renderer in Tesserae)", env.RenderID, err)
		}
		var buf bytes.Buffer
		if err := frame.EncodePNG(&buf, img); err != nil {
			return err
		}
		entry.Format = "bin/" + string(kind)
		name = strings.TrimSuffix(name, filepath.Ext(name)) + ".png"
		reader = bytes.NewReader(buf.Bytes())
	default:
		return fmt.Errorf("frame format %q is not supported by this client", env.Format)
	}
	saved, err := a.cache.Put(name, reader, entry, maxFrameBytes, 8)
	if err != nil {
		return fmt.Errorf("cache frame: %w", err)
	}
	a.mu.Lock()
	a.state.LastFrameAt = time.Now()
	a.state.RendererID = env.RendererID
	a.state.RendererMismatch = rendererMismatch(a.panel, env.RendererID)
	a.mu.Unlock()
	a.sendImage(saved, false)
	a.record(t.reason, true, fmt.Sprintf("painted %s (%s, %dx%d)", env.RenderID, entry.Format, entry.Width, entry.Height))
	return nil
}

func (a *app) failCycle(t trigger, err error) {
	a.mu.Lock()
	a.failures++
	if a.backoff == 0 {
		a.backoff = time.Minute
	} else if a.backoff < 15*time.Minute {
		a.backoff *= 2
	}
	backoff := a.backoff
	cfg := a.cfg
	a.mu.Unlock()
	if wait := tesserae.RetryAfter(err); wait > 0 {
		backoff = wait
		if backoff > 24*time.Hour {
			backoff = 24 * time.Hour
		}
	}
	a.record(t.reason, false, safeError(err))
	a.sendError("Refresh failed; the last screen stays visible", err)
	a.forwardLog("error", t.reason+": "+safeError(err))
	sleep, reason := a.powerPlan(cfg, sysinfo.ReadBattery())
	a.mu.Lock()
	a.powerReason = reason
	a.mu.Unlock()
	a.scheduleNext(backoff, sleep, "retry")
	a.sendState()
}

func (a *app) forwardLog(level, msg string) {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if !cfg.ForwardLogs || !cfg.Paired() {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	session := tesserae.Session{Base: cfg.ServerURL, DeviceID: cfg.DeviceID, Token: cfg.DeviceToken}
	if err := a.client.Log(ctx, session, level, msg); err != nil {
		log.Printf("log forwarding failed: %v", err)
	}
}

// scheduleNext records the next refresh time, arms the RTC alarm when the
// tablet is going to sleep, and plans the suspend.
func (a *app) scheduleNext(d time.Duration, sleep bool, why string) {
	if d < 0 {
		d = 0
	}
	next := time.Now().Add(d).Truncate(time.Second)
	a.mu.Lock()
	cfg := a.cfg
	a.nextRefresh = next
	a.sleepPlanned = sleep
	a.wakeAlarmError = ""
	a.mu.Unlock()
	a.signalSchedule()

	if sleep && a.wake != nil {
		lead := time.Duration(cfg.WakeLeadSeconds) * time.Second
		alarm := next.Add(-lead)
		if alarm.Before(time.Now().Add(10 * time.Second)) {
			alarm = time.Now().Add(10 * time.Second)
		}
		if err := a.wake.Set(alarm); err != nil {
			log.Printf("RTC wake alarm update failed: %v", err)
			a.mu.Lock()
			a.wakeAlarmError = safeError(err)
			a.mu.Unlock()
		}
	} else if a.wake != nil {
		if err := a.wake.Clear(); err != nil {
			log.Printf("RTC wake alarm clear failed: %v", err)
		}
	} else if sleep {
		a.mu.Lock()
		a.wakeAlarmError = "this firmware does not expose a writable RTC wake alarm"
		a.mu.Unlock()
	}

	a.mu.Lock()
	if sleep && cfg.ActiveSuspend && a.wake != nil && a.wakeAlarmError == "" && d > time.Duration(cfg.SuspendGraceSeconds+cfg.WakeLeadSeconds+15)*time.Second {
		a.suspendAt = wallNow().Add(time.Duration(cfg.SuspendGraceSeconds) * time.Second)
		a.suspendReason = why
	} else {
		a.suspendAt = time.Time{}
		a.suspendReason = ""
	}
	a.mu.Unlock()
	a.signalSuspender()
}

func (a *app) clearSchedule() {
	a.mu.Lock()
	a.nextRefresh = time.Time{}
	a.suspendAt = time.Time{}
	a.sleepPlanned = false
	a.mu.Unlock()
	if a.wake != nil {
		_ = a.wake.Clear()
	}
	a.signalSchedule()
	a.signalSuspender()
}

func (a *app) signalSuspender() {
	select {
	case a.suspendSignal <- struct{}{}:
	default:
	}
}

// suspender puts the tablet to sleep once the grace period after a refresh
// has passed without the user touching the screen or opening a panel.
func (a *app) suspender() {
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		select {
		case <-a.suspendSignal:
		case <-timer.C:
		case <-a.ctx.Done():
			return
		}
		a.mu.RLock()
		at := a.suspendAt
		busy := a.uiBusy
		activity := a.activityAt
		grace := time.Duration(a.cfg.SuspendGraceSeconds) * time.Second
		next := a.nextRefresh
		started := a.startedAt
		a.mu.RUnlock()
		if at.IsZero() {
			continue
		}
		earliest := at
		if t := activity.Add(grace); t.After(earliest) {
			earliest = t
		}
		if t := started.Add(startupNoSuspend); t.After(earliest) {
			earliest = t
		}
		if busy {
			// Re-check when the panel closes; the frontend signals that.
			continue
		}
		if wait := time.Until(earliest); wait > 0 {
			resetTimer(timer, wait)
			continue
		}
		if next.IsZero() || time.Until(next) < 20*time.Second {
			continue
		}
		a.doSuspend("scheduled")
	}
}

func (a *app) doSuspend(why string) {
	a.mu.Lock()
	a.suspendAt = time.Time{}
	next := a.nextRefresh
	a.mu.Unlock()
	if a.wake != nil && !next.IsZero() {
		// Re-arm right before sleeping so the alarm reflects the final plan.
		a.mu.RLock()
		lead := time.Duration(a.cfg.WakeLeadSeconds) * time.Second
		a.mu.RUnlock()
		alarm := next.Add(-lead)
		if alarm.Before(time.Now().Add(10 * time.Second)) {
			alarm = time.Now().Add(10 * time.Second)
		}
		if err := a.wake.Set(alarm); err != nil {
			log.Printf("refusing to suspend without a wake alarm: %v", err)
			a.mu.Lock()
			a.wakeAlarmError = safeError(err)
			a.mu.Unlock()
			a.sendState()
			return
		}
	}
	log.Printf("suspending (%s); next refresh %s", why, next.Format(time.RFC3339))
	a.record("sleep", true, fmt.Sprintf("%s; wake at %s", why, next.Local().Format("15:04:05")))
	a.sendState()
	if err := power.Suspend(a.ctx); err != nil {
		log.Printf("suspend failed: %v", err)
		a.sendError("Could not put the tablet to sleep", err)
	}
}

func (a *app) sleepNow() {
	a.mu.RLock()
	next := a.nextRefresh
	a.mu.RUnlock()
	if next.IsZero() || time.Until(next) < 30*time.Second {
		a.sendStatus("Nothing to sleep for yet; a refresh is due")
		return
	}
	a.mu.Lock()
	a.uiBusy = false
	a.mu.Unlock()
	a.doSuspend("requested")
}

// testConnection checks the server from the settings screen without pairing.
func (a *app) testConnection(contents string) {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if strings.TrimSpace(contents) != "" {
		var candidate config.Config
		if err := json.Unmarshal([]byte(contents), &candidate); err == nil {
			candidate.DeviceToken = cfg.DeviceToken
			if err := candidate.Normalize(); err != nil {
				a.send(msgTestResult, mustJSON(map[string]any{"ok": false, "message": safeError(err)}))
				return
			}
			cfg = candidate
		}
	}
	if cfg.ServerURL == "" {
		a.send(msgTestResult, mustJSON(map[string]any{"ok": false, "message": "Enter the server address first"}))
		return
	}
	if cfg.DeviceID == "" {
		cfg.DeviceID = a.panel.DefaultDeviceID(a.mac)
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	if err := a.client.Health(ctx, cfg.ServerURL); err != nil {
		a.send(msgTestResult, mustJSON(map[string]any{"ok": false, "message": "Server not reachable: " + safeError(err)}))
		return
	}
	probe, err := a.client.ProbeKind(ctx, cfg.ServerURL, a.identity(cfg, a.panel.Kind))
	msg := "Tesserae answered. "
	switch probe {
	case tesserae.KindExists:
		msg += "It knows the " + a.panel.Kind + " hardware kind."
	case tesserae.KindMissing:
		msg += "It does not have the " + a.panel.Kind + " hardware entry installed; the app will pair as " + device.FallbackKind + " instead (see the README to add it)."
	default:
		msg += "Could not check the hardware kind"
		if err != nil {
			msg += ": " + safeError(err)
		}
	}
	a.send(msgTestResult, mustJSON(map[string]any{"ok": true, "message": msg}))
}

// rendererMismatch explains, in a sentence, when the server renders for a
// different kind of device than this tablet announced. The usual cause is a
// MAC auto-claim onto a device record created by another client (for example
// the TRMNL app's auto-provisioned trmnl_client), which the server keeps
// because it never moves a device across protocols on its own.
func rendererMismatch(panel device.Profile, rendererID string) string {
	renderer, _, _ := strings.Cut(rendererID, "__")
	if renderer == "" {
		return ""
	}
	expected := []string{"esp32_gray_bin", "esp32_bin"}
	if panel.Color {
		expected = []string{"circuitpython_png", "pi_png", "esp32_bin"}
	}
	for _, ok := range expected {
		if renderer == ok {
			return ""
		}
	}
	return fmt.Sprintf("the server renders this device with %s, not the %s renderer the %s kind uses; it probably matched an older device record for this tablet. Delete that device in Tesserae (Settings → Devices), then tap Forget pairing here to pair again", renderer, expected[0], panel.Kind)
}

// wallNow is time.Now without its monotonic reading, for timestamps that are
// compared across a suspend.
func wallNow() time.Time { return time.Now().Round(0) }
