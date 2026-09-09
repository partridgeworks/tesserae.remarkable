// Command tesserae-remarkable is the AppLoad backend for the Tesserae client.
// It pairs with a Tesserae server, polls for frames, paints them through the
// QML frontend and puts the tablet to sleep between refreshes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"tesserae-remarkable/backend/internal/batterytest"
	"tesserae-remarkable/backend/internal/brightness"
	"tesserae-remarkable/backend/internal/cache"
	"tesserae-remarkable/backend/internal/config"
	"tesserae-remarkable/backend/internal/device"
	"tesserae-remarkable/backend/internal/power"
	"tesserae-remarkable/backend/internal/protocol"
	"tesserae-remarkable/backend/internal/sysinfo"
	"tesserae-remarkable/backend/internal/tesserae"
	"tesserae-remarkable/backend/internal/update"
)

var version = "dev"

// Message types shared with app/ui/Tesserae.qml.
const (
	msgInitialize             uint32 = 1
	msgSaveConfig             uint32 = 2
	msgTestConnection         uint32 = 3
	msgRefresh                uint32 = 4 // poll now, honouring the cached ETag
	msgFetchLatest            uint32 = 5 // poll now and force a full frame
	msgSetBrightness          uint32 = 6
	msgClearCache             uint32 = 7
	msgDiagnostics            uint32 = 8
	msgResume                 uint32 = 10
	msgResetSettings          uint32 = 11
	msgPrevious               uint32 = 12
	msgUpdatePreferences      uint32 = 13
	msgBatteryStart           uint32 = 14
	msgBatteryStop            uint32 = 15
	msgBatteryReset           uint32 = 16
	msgSaveBrightnessSchedule uint32 = 17
	msgPairWithCode           uint32 = 18
	msgForgetDevice           uint32 = 19
	msgUserActivity           uint32 = 20 // {"busy": bool}
	msgSleepNow               uint32 = 21
	msgState                  uint32 = 101
	msgImage                  uint32 = 102
	msgStatus                 uint32 = 103
	msgError                  uint32 = 104
	msgHistory                uint32 = 105
	msgTestResult             uint32 = 106
	msgDiagnosticsResult      uint32 = 107
	msgBatteryTest            uint32 = 108
)

type historyEntry struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
}

type trigger struct {
	reason   string
	dropETag bool
	manual   bool
}

// runtimeState survives restarts so a resume after a long sleep does not
// forget which frame is on the glass or what the server last asked for.
type runtimeState struct {
	Phase         string                 `json:"phase"` // unconfigured, discovering, paired
	PairingError  string                 `json:"pairing_error,omitempty"`
	KindFallback  bool                   `json:"kind_fallback"`
	LastDiscover  time.Time              `json:"last_discover,omitempty"`
	ServerConfig  map[string]any         `json:"server_config,omitempty"`
	NextPollS     int                    `json:"next_poll_s,omitempty"`
	WakeAt        int64                  `json:"wake_at,omitempty"`
	ServerTime    int64                  `json:"server_time,omitempty"`
	LocalTime     string                 `json:"local_time,omitempty"`
	TZ            string                 `json:"tz,omitempty"`
	LastStatusAt  time.Time              `json:"last_status_at,omitempty"`
	LastFrameAt   time.Time              `json:"last_frame_at,omitempty"`
	NoFrame       bool                   `json:"no_frame"`
	Rotation      *tesserae.RotationInfo `json:"rotation,omitempty"`
	ChargingSince time.Time              `json:"charging_since,omitempty"`
	// RendererID is the renderer named in the last frame envelope and
	// RendererMismatch a warning when it is not one this panel expects.
	RendererID       string `json:"renderer_id,omitempty"`
	RendererMismatch string `json:"renderer_mismatch,omitempty"`
}

type app struct {
	mu                               sync.RWMutex
	batteryMu                        sync.Mutex
	cfg                              config.Config
	state                            runtimeState
	configPath, dataDir, historyPath string
	statePath, batteryPath           string
	conn                             *protocol.Connection
	client                           *tesserae.Client
	cache                            cache.Store
	panel                            device.Profile
	mac                              string
	light                            *brightness.Device
	wake                             *power.RTC
	history                          []historyEntry
	triggers                         chan trigger
	ctx                              context.Context
	cancel                           context.CancelFunc
	restoreOnce                      sync.Once
	guardDisarm                      string
	brightnessScheduleChanged        chan struct{}
	batteryTest                      batterytest.State
	updates                          *update.Checker
	updateResult                     update.Result

	// Scheduling and power, guarded by mu.
	nextRefresh    time.Time
	wakeAlarmError string
	startedAt      time.Time
	activityAt     time.Time
	uiBusy         bool
	suspendAt      time.Time // zero when no suspend is planned
	suspendReason  string
	powerReason    string
	sleepPlanned   bool
	cycleRunning   bool
	backoff        time.Duration
	failures       int
	suspendSignal  chan struct{}
	scheduleSignal chan struct{}
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--self-check" {
		if err := selfCheck(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Tesserae AppLoad bundle is valid")
		return
	}
	if len(os.Args) < 2 {
		log.Fatal("AppLoad socket path is required")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	dataDir := filepath.Join(home, ".local", "share", "tesserae-remarkable")
	configPath := filepath.Join(home, ".config", "tesserae-remarkable", "config.json")
	cacheDir := filepath.Join(home, ".cache", "tesserae-remarkable")
	for _, p := range []string{dataDir, filepath.Dir(configPath), cacheDir} {
		if err := os.MkdirAll(p, 0700); err != nil {
			log.Fatal(err)
		}
	}
	logPath := filepath.Join(dataDir, "tesserae.log")
	rotateLog(logPath, 1<<20)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		defer lf.Close()
		log.SetOutput(lf)
	}
	lock, err := acquireLock(filepath.Join(dataDir, "backend.lock"))
	if err != nil {
		log.Fatal(err)
	}
	defer lock()
	cleanupTemps(dataDir, filepath.Dir(configPath), cacheDir)
	cfg, err := config.Load(configPath)
	if err != nil {
		log.Printf("config load failed: %v", err)
		cfg = config.Defaults()
	}
	conn, err := protocol.Dial(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{
		cfg: cfg, configPath: configPath, dataDir: dataDir,
		historyPath: filepath.Join(dataDir, "history.json"),
		statePath:   filepath.Join(dataDir, "state.json"),
		batteryPath: filepath.Join(dataDir, "battery-test.json"),
		conn:        conn, client: tesserae.New(), cache: cache.Store{Dir: cacheDir},
		triggers: make(chan trigger, 4), brightnessScheduleChanged: make(chan struct{}, 1),
		suspendSignal: make(chan struct{}, 1), scheduleSignal: make(chan struct{}, 1),
		ctx: ctx, cancel: cancel, startedAt: time.Now().Round(0), activityAt: time.Now().Round(0),
	}
	a.client.UserAgent = "tesserae-remarkable/" + version
	a.panel = device.Detect()
	a.mac = sysinfo.ReadMAC()
	log.Printf("tesserae-remarkable %s on %s (%dx%d, colour=%t, front light=%t, mac=%s)", version, a.panel.Name, a.panel.Width, a.panel.Height, a.panel.Color, a.panel.Frontlight, a.mac)
	a.loadState()
	a.loadHistory()
	a.updates = update.New()
	if saved, e := batterytest.Load(a.batteryPath); e == nil {
		a.batteryTest = saved
	} else {
		log.Printf("battery test load failed: %v", e)
	}
	if light, e := brightness.Discover("/sys/class/backlight"); e == nil {
		a.light = light
		a.startBrightnessGuard()
		if !cfg.UseSystemBrightness {
			if err := a.applyConfiguredBrightness(time.Now()); err != nil {
				log.Printf("saved brightness could not be applied: %v", err)
			}
		}
	} else if a.panel.Frontlight {
		log.Printf("frontlight unavailable: %v", e)
	}
	if rtc, e := power.Discover("/sys/class/rtc"); e == nil {
		a.wake = rtc
	} else {
		log.Printf("RTC wake unavailable: %v", e)
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case s := <-sigs:
			log.Printf("received %s", s)
		case <-ctx.Done():
		}
		a.cleanup()
		_ = conn.Close()
		cancel()
	}()
	go a.scheduler()
	go a.suspender()
	go a.clockWatcher()
	go a.brightnessScheduler()
	go a.batterySampler()
	go a.updateWatcher()
	if e, ok := a.cache.Latest(); ok && cfg.StartWithCacheOffline {
		a.sendImage(e, true)
	}
	for {
		m, err := conn.Receive()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) && ctx.Err() == nil {
				log.Printf("AppLoad receive ended: %v", err)
			}
			break
		}
		if m.Type == protocol.SystemTerminate {
			break
		}
		a.handle(m)
	}
	a.cleanup()
}

func (a *app) handle(m protocol.Message) {
	a.noteActivity()
	switch m.Type {
	case msgInitialize:
		a.sendState()
		a.sendHistory()
		a.sendBatteryTest()
		a.queue(trigger{reason: "startup"})
	case msgSaveConfig:
		a.saveConfigMessage(m.Contents)
	case msgTestConnection:
		go a.testConnection(m.Contents)
	case msgRefresh:
		a.queue(trigger{reason: "manual refresh", manual: true})
	case msgFetchLatest:
		a.queue(trigger{reason: "fetch latest", dropETag: true, manual: true})
	case msgSetBrightness:
		var v struct {
			Percent int `json:"percent"`
		}
		if json.Unmarshal([]byte(m.Contents), &v) == nil {
			if err := a.setBrightness(v.Percent); err != nil {
				a.sendError("Brightness change failed", err)
			} else {
				a.sendState()
			}
		}
	case msgClearCache:
		_ = a.cache.Clear()
		a.sendStatus("Cache cleared")
	case msgDiagnostics:
		a.send(msgDiagnosticsResult, a.diagnostics())
	case msgResume:
		a.recordBatteryWake()
		_ = a.applyConfiguredBrightness(time.Now())
		a.onResume("frontend resume")
	case msgResetSettings:
		a.resetSettings()
	case msgPrevious:
		a.showPrevious()
	case msgUpdatePreferences:
		a.updatePreferences(m.Contents)
	case msgBatteryStart:
		a.startBatteryTest()
	case msgBatteryStop:
		a.stopBatteryTest()
	case msgBatteryReset:
		a.resetBatteryTest()
	case msgSaveBrightnessSchedule:
		a.saveBrightnessSchedule(m.Contents)
	case msgPairWithCode:
		var v struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(m.Contents), &v); err != nil {
			a.sendError("Invalid pairing code", err)
			return
		}
		go a.pairWithCode(v.Code)
	case msgForgetDevice:
		a.forgetDevice()
	case msgUserActivity:
		var v struct {
			Busy bool `json:"busy"`
		}
		_ = json.Unmarshal([]byte(m.Contents), &v)
		a.mu.Lock()
		a.uiBusy = v.Busy
		a.mu.Unlock()
		a.signalSuspender()
	case msgSleepNow:
		go a.sleepNow()
	}
}

func (a *app) saveConfigMessage(contents string) {
	var next config.Config
	if err := json.Unmarshal([]byte(contents), &next); err != nil {
		a.sendError("Invalid settings", err)
		return
	}
	a.mu.RLock()
	old := a.cfg
	a.mu.RUnlock()
	// The frontend never sees the token; carry it over unless the server
	// changed, which Normalize handles.
	next.DeviceToken = old.DeviceToken
	next.PairedKind = old.PairedKind
	next.PairedServerURL = old.PairedServerURL
	if next.DeviceID == "" {
		next.DeviceID = a.panel.DefaultDeviceID(a.mac)
	}
	if next.DeviceName == "" {
		next.DeviceName = a.panel.Name
	}
	if err := next.Normalize(); err != nil {
		a.sendError("Invalid settings", err)
		return
	}
	// A new device id on an already-paired device means pairing again: the
	// token is bound to the id the server assigned.
	if old.Paired() && next.DeviceID != old.DeviceID {
		next.DeviceToken, next.PairedKind, next.PairedServerURL = "", "", ""
	}
	if err := config.Save(a.configPath, next); err != nil {
		a.sendError("Could not save settings", err)
		return
	}
	a.mu.Lock()
	a.cfg = next
	if !next.Paired() {
		a.state.Phase = phaseFor(next)
		a.state.PairingError = ""
	}
	a.mu.Unlock()
	a.saveState()
	if a.light != nil {
		if next.UseSystemBrightness {
			_ = a.light.Restore()
		} else {
			_ = a.applyConfiguredBrightness(time.Now())
		}
	}
	a.signalBrightnessScheduleChanged()
	if e, ok := a.cache.Latest(); ok {
		a.sendImage(e, true)
	}
	a.sendStatus("Settings saved")
	a.sendState()
	if next.UpdateCheck && !old.UpdateCheck {
		go a.checkForUpdate()
	}
	if next.ServerURL != old.ServerURL || next.DeviceID != old.DeviceID || !old.Paired() || next.PowerMode != old.PowerMode {
		a.queue(trigger{reason: "settings changed", manual: true})
	} else {
		a.signalSchedule()
	}
}

func (a *app) updatePreferences(contents string) {
	var p struct {
		Invert              *bool `json:"invert"`
		UseSystemBrightness *bool `json:"use_system_brightness"`
	}
	if err := json.Unmarshal([]byte(contents), &p); err != nil {
		a.sendError("Invalid preference", err)
		return
	}
	a.mu.Lock()
	if p.Invert != nil {
		a.cfg.Invert = *p.Invert
	}
	if p.UseSystemBrightness != nil {
		a.cfg.UseSystemBrightness = *p.UseSystemBrightness
	}
	cfg := a.cfg
	a.mu.Unlock()
	if err := config.Save(a.configPath, cfg); err != nil {
		a.sendError("Could not save preference", err)
		return
	}
	if p.UseSystemBrightness != nil && a.light != nil {
		if *p.UseSystemBrightness {
			_ = a.light.Restore()
		} else {
			_ = a.applyConfiguredBrightness(time.Now())
		}
	}
	a.signalBrightnessScheduleChanged()
	if e, ok := a.cache.Latest(); ok {
		a.sendImage(e, true)
	}
	a.sendState()
}

func (a *app) resetSettings() {
	a.mu.RLock()
	old := a.cfg
	a.mu.RUnlock()
	next := config.Defaults()
	// Keep the pairing: a settings reset is not a request to re-register.
	next.ServerURL, next.DeviceID, next.DeviceName = old.ServerURL, old.DeviceID, old.DeviceName
	next.DeviceToken, next.PairedKind, next.PairedServerURL = old.DeviceToken, old.PairedKind, old.PairedServerURL
	if err := config.Save(a.configPath, next); err != nil {
		a.sendError("Reset failed", err)
		return
	}
	a.mu.Lock()
	a.cfg = next
	a.mu.Unlock()
	if a.light != nil {
		_ = a.light.Restore()
	}
	a.signalBrightnessScheduleChanged()
	if e, ok := a.cache.Latest(); ok {
		a.sendImage(e, true)
	}
	a.sendState()
	a.sendStatus("Settings reset (pairing kept)")
	a.signalSchedule()
}

func (a *app) saveBrightnessSchedule(contents string) {
	var schedule struct {
		Enabled bool  `json:"enabled"`
		Slots   []int `json:"slots"`
	}
	if err := json.Unmarshal([]byte(contents), &schedule); err != nil {
		a.sendError("Invalid brightness schedule", err)
		return
	}
	a.mu.RLock()
	next := a.cfg
	a.mu.RUnlock()
	next.BrightnessScheduleEnabled = schedule.Enabled
	next.BrightnessSchedule = append([]int(nil), schedule.Slots...)
	if schedule.Enabled {
		next.UseSystemBrightness = false
	}
	if err := next.Normalize(); err != nil {
		a.sendError("Invalid brightness schedule", err)
		return
	}
	if err := config.Save(a.configPath, next); err != nil {
		a.sendError("Could not save brightness schedule", err)
		return
	}
	a.mu.Lock()
	a.cfg = next
	a.mu.Unlock()
	if err := a.applyConfiguredBrightness(time.Now()); err != nil {
		a.sendError("Brightness schedule could not be applied", err)
	} else {
		a.sendStatus("Brightness schedule saved")
	}
	a.signalBrightnessScheduleChanged()
	a.sendState()
}

func (a *app) forgetDevice() {
	a.mu.Lock()
	a.cfg.DeviceToken, a.cfg.PairedKind, a.cfg.PairedServerURL = "", "", ""
	cfg := a.cfg
	a.state.Phase = phaseFor(cfg)
	a.state.PairingError = ""
	a.state.KindFallback = false
	a.state.ServerConfig = nil
	a.state.NoFrame = false
	a.state.RendererID = ""
	a.state.RendererMismatch = ""
	a.mu.Unlock()
	if err := config.Save(a.configPath, cfg); err != nil {
		a.sendError("Could not forget the device", err)
		return
	}
	a.saveState()
	a.sendStatus("Pairing forgotten. Delete the device in Tesserae too if you want a clean start.")
	a.sendState()
	a.queue(trigger{reason: "re-pair", manual: true})
}

func phaseFor(cfg config.Config) string {
	switch {
	case cfg.ServerURL == "":
		return "unconfigured"
	case cfg.Paired():
		return "paired"
	}
	return "discovering"
}

func (a *app) setBrightness(percent int) error {
	if a.light == nil {
		return errors.New("frontlight control is unavailable")
	}
	if err := a.light.SetPercent(percent); err != nil {
		return err
	}
	a.mu.Lock()
	a.cfg.BrightnessPercent = percent
	cfg := a.cfg
	a.mu.Unlock()
	_ = config.Save(a.configPath, cfg)
	return nil
}

func (a *app) loadState() {
	b, err := os.ReadFile(a.statePath)
	if err == nil {
		_ = json.Unmarshal(b, &a.state)
	}
	a.state.Phase = phaseFor(a.cfg)
}

func (a *app) saveState() {
	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()
	atomicJSON(a.statePath, st, 0600)
}

func (a *app) noteActivity() {
	a.mu.Lock()
	a.activityAt = wallNow()
	a.mu.Unlock()
	a.signalSuspender()
}

func (a *app) sendState() {
	a.mu.RLock()
	cfg := config.Redacted(a.cfg)
	full := a.cfg
	st := a.state
	nextRefresh := a.nextRefresh
	wakeAlarmError := a.wakeAlarmError
	suspendAt := a.suspendAt
	suspendReason := a.suspendReason
	powerReason := a.powerReason
	sleepPlanned := a.sleepPlanned
	latest := a.updateResult
	failures := a.failures
	a.mu.RUnlock()
	battery := sysinfo.ReadBattery()
	saving := a.batterySaving(full, battery)
	state := map[string]any{
		"config":             cfg,
		"version":            version,
		"device":             a.panel,
		"detected_mac":       a.mac,
		"default_device_id":  a.panel.DefaultDeviceID(a.mac),
		"battery_percent":    battery.Percent,
		"battery_status":     battery.Status,
		"charging":           battery.Charging(),
		"battery_saving":     saving,
		"paired":             full.Paired(),
		"phase":              st.Phase,
		"pairing_error":      st.PairingError,
		"kind":               a.panel.Kind,
		"kind_fallback":      st.KindFallback,
		"paired_kind":        full.PairedKind,
		"server_config":      st.ServerConfig,
		"next_poll_s":        st.NextPollS,
		"wake_at":            st.WakeAt,
		"local_time":         st.LocalTime,
		"tz":                 st.TZ,
		"no_frame":           st.NoFrame,
		"rotation":           st.Rotation,
		"last_status_at":     st.LastStatusAt,
		"wake_available":     a.wake != nil,
		"suspend_available":  power.SuspendAvailable(),
		"sleep_planned":      sleepPlanned,
		"power_reason":       powerReason,
		"consecutive_errors": failures,
		"renderer_id":        st.RendererID,
		"renderer_mismatch":  st.RendererMismatch,
	}
	if scheduled, ok := full.ScheduledBrightness(time.Now()); ok && !full.UseSystemBrightness {
		state["brightness_schedule_active"] = true
		state["scheduled_brightness_percent"] = scheduled
	}
	if latest.Latest != "" {
		state["update"] = latest
	}
	if !nextRefresh.IsZero() {
		state["next_refresh"] = nextRefresh
	}
	if !suspendAt.IsZero() {
		state["suspend_at"] = suspendAt
		state["suspend_reason"] = suspendReason
	}
	if wakeAlarmError != "" {
		state["wake_alarm_error"] = wakeAlarmError
	}
	if a.light != nil {
		if _, err := a.light.Read(); err == nil {
			state["brightness"] = a.light.Snapshot()
			state["brightness_percent"] = a.light.Percent()
		}
	}
	if e, ok := a.cache.Latest(); ok {
		state["last_refresh"] = e.SavedAt
		state["frame"] = map[string]any{"render_id": e.RenderID, "renderer_id": e.RendererID, "format": e.Format, "width": e.Width, "height": e.Height}
	}
	a.send(msgState, mustJSON(state))
}

func (a *app) sendImage(e cache.Entry, cached bool) {
	path := e.Path
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	if cfg.Invert || cfg.Dither == "auto" {
		if rendered, err := a.renderedView(e.Path, cfg); err == nil {
			path = rendered
		} else {
			log.Printf("render failed, showing the original screen: %v", err)
		}
	}
	a.send(msgImage, mustJSON(map[string]any{"path": "file://" + path, "cached": cached, "saved_at": e.SavedAt}))
}

func (a *app) sendStatus(s string) { a.send(msgStatus, mustJSON(map[string]string{"message": s})) }
func (a *app) sendError(prefix string, err error) {
	log.Printf("%s: %v", prefix, err)
	a.send(msgError, mustJSON(map[string]string{"message": prefix + ": " + safeError(err)}))
}
func (a *app) send(typ uint32, s string) {
	if err := a.conn.Send(typ, s); err != nil && a.ctx.Err() == nil {
		log.Printf("send failed: %v", err)
	}
}
func (a *app) queue(t trigger) {
	select {
	case a.triggers <- t:
	default:
		a.sendStatus("Refresh already queued")
	}
}

func (a *app) showPrevious() {
	es, err := a.cache.Entries()
	if err != nil || len(es) < 2 {
		a.sendStatus("No previous cached screen")
		return
	}
	a.sendImage(es[1], true)
	a.sendStatus("Showing the previous screen")
}

func (a *app) diagnostics() string {
	a.mu.RLock()
	cfg := config.Redacted(a.cfg)
	st := a.state
	nextRefresh := a.nextRefresh
	suspendAt := a.suspendAt
	powerReason := a.powerReason
	a.mu.RUnlock()
	m := map[string]any{
		"version": version, "config": cfg, "state": st, "device": a.panel, "mac": a.mac,
		"cache_dir": a.cache.Dir, "data_dir": a.dataDir,
		"battery": sysinfo.ReadBattery(), "rssi": sysinfo.ReadRSSI(), "ip": sysinfo.ReadIP(),
		"display":    sysinfo.ReadTrimmed("/sys/class/graphics/fb0/virtual_size"),
		"os":         sysinfo.ReadTrimmed("/etc/os-release"),
		"wake_alarm": a.wake, "suspend_available": power.SuspendAvailable(),
		"next_refresh": nextRefresh, "suspend_at": suspendAt, "power_reason": powerReason,
	}
	if a.wake != nil {
		m["wake_alarm_value"] = sysinfo.ReadTrimmed(a.wake.AlarmPath)
	}
	if e, ok := a.cache.Latest(); ok {
		m["frame"] = e
	}
	a.batteryMu.Lock()
	m["battery_test"] = a.batteryTest.Snapshot(time.Now().UTC(), readBatteryStatus())
	a.batteryMu.Unlock()
	if a.light != nil {
		m["brightness"] = a.light.Snapshot()
	}
	return mustJSON(m)
}

func (a *app) cleanup() {
	a.restoreOnce.Do(func() {
		a.mu.RLock()
		restore := a.cfg.RestoreBrightnessOnExit
		a.mu.RUnlock()
		if restore && a.light != nil {
			if err := a.light.Restore(); err != nil {
				log.Printf("brightness restore failed: %v", err)
			}
		}
		if a.guardDisarm != "" {
			_ = os.WriteFile(a.guardDisarm, []byte("ok\n"), 0600)
		}
		if a.wake != nil {
			if err := a.wake.Clear(); err != nil {
				log.Printf("RTC wake alarm clear failed: %v", err)
			}
		}
		a.cancel()
	})
}
