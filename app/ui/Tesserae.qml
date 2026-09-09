pragma ComponentBehavior: Bound
import QtQuick 2.5
import QtQuick.Controls 2.5
import net.asivery.AppLoad 1.0

Rectangle {
    id: root
    anchors.fill: parent
    color: "#e8e6df"
    signal close

    property var appState: ({})
    property var appConfig: ({
        server_url: "", allow_insecure_http: false, device_id: "", device_name: "",
        power_mode: "auto", charging_awake_hours: 4, active_suspend: true,
        suspend_grace_seconds: 20, wake_lead_seconds: 10,
        minimum_refresh_seconds: 60, battery_saver_percent: 20,
        fit_mode: "fit", orientation: "auto", invert: false, dither: "off",
        use_system_brightness: true, restore_brightness_on_exit: true, brightness_percent: 50,
        brightness_schedule_enabled: false, brightness_schedule: [],
        start_with_cache_offline: true, forward_logs: true, logging_level: "info", update_check: false
    })
    property string dashboardSource: ""
    property bool dashboardAvailable: false
    property var batteryTest: ({active:false, samples:[], estimate_available:false})
    property string statusText: "Starting…"
    property bool offline: false
    property bool controlsVisible: false
    property bool settingsVisible: false
    property bool brightnessScheduleVisible: false
    property bool paired: false
    property string phase: "unconfigured"
    property bool initialized: false
    // The reMarkable 1 and 2 have no front light, so those controls are hidden
    // rather than shown permanently disabled. The backend reports the panel it
    // detected; until it does, assume there is none.
    property bool hasFrontlight: root.appState.device !== undefined && root.appState.device.frontlight === true
    property bool colourPanel: root.appState.device !== undefined && root.appState.device.color === true
    property int cleaningPhase: 0
    property var scheduleSlots: []
    property var scheduleDayNames: ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"]
    property int scheduleStartDay: -1
    property int scheduleEndDay: -1
    property int scheduleStartSlot: -1
    property int scheduleEndSlot: -1
    property bool scheduleDirty: false
    // The reMarkable on-screen keyboard opens when a field takes focus and has
    // no key of its own that closes it again, so the app has to offer the way
    // out. Tracking the fields directly is more dependable than asking the
    // platform input method whether its panel is on screen.
    property bool keyboardVisible: serverURL.activeFocus || deviceID.activeFocus || deviceName.activeFocus
                                   || pairingCode.activeFocus || minRefresh.activeFocus || graceSeconds.activeFocus
                                   || chargingHours.activeFocus

    function unloading() { endpoint.terminate() }
    function fitValue() {
        if (appConfig.fit_mode === "fill") return Image.PreserveAspectCrop
        if (appConfig.fit_mode === "stretch") return Image.Stretch
        return Image.PreserveAspectFit
    }
    function powerModeValue() { return ["auto", "sleep", "awake"][powerMode.currentIndex] || "auto" }
    function configFromFields() {
        return {
            server_url: serverURL.text,
            allow_insecure_http: allowInsecure.checked,
            device_id: deviceID.text,
            device_name: deviceName.text,
            power_mode: powerModeValue(),
            charging_awake_hours: parseInt(chargingHours.text || "4"),
            active_suspend: activeSuspend.checked,
            suspend_grace_seconds: parseInt(graceSeconds.text || "20"),
            wake_lead_seconds: appConfig.wake_lead_seconds === undefined ? 10 : appConfig.wake_lead_seconds,
            minimum_refresh_seconds: parseInt(minRefresh.text || "60"),
            battery_saver_percent: batterySaver.checked ? 20 : 0,
            fit_mode: fitMode.currentText.toLowerCase(),
            orientation: orientation.currentText.toLowerCase(),
            invert: invertMode.checked,
            dither: ditherMode.checked ? "auto" : "off",
            // Preserve settings that have no on-device control rather than
            // resetting them every time this page is saved.
            dither_palette: appConfig.dither_palette,
            use_system_brightness: settingsUseSystemBrightness.checked,
            restore_brightness_on_exit: restoreBrightness.checked,
            brightness_percent: Math.round(settingsBrightness.value),
            brightness_schedule_enabled: !!appConfig.brightness_schedule_enabled,
            brightness_schedule: appConfig.brightness_schedule || [],
            start_with_cache_offline: startCached.checked,
            forward_logs: forwardLogs.checked,
            logging_level: logLevel.currentText.toLowerCase(),
            history_limit: appConfig.history_limit || 30,
            update_check: updateCheck.checked
        }
    }
    function applyState(s) {
        appState = s
        appConfig = s.config || appConfig
        paired = !!s.paired
        phase = s.phase || "unconfigured"
        if (s.brightness_percent !== undefined) {
            brightness.value = s.brightness_percent
            settingsBrightness.value = appConfig.brightness_percent === undefined ? s.brightness_percent : appConfig.brightness_percent
        }
        useSystemBrightness.checked = !!appConfig.use_system_brightness
        settingsUseSystemBrightness.checked = !!appConfig.use_system_brightness
        if (!initialized && !appConfig.server_url) settingsVisible = true
    }
    function configureFields() {
        var c = appConfig
        serverURL.text = c.server_url || ""
        allowInsecure.checked = !!c.allow_insecure_http
        deviceID.text = c.device_id || appState.default_device_id || ""
        deviceName.text = c.device_name || (appState.device ? appState.device.name : "")
        pairingCode.text = ""
        powerMode.currentIndex = c.power_mode === "sleep" ? 1 : (c.power_mode === "awake" ? 2 : 0)
        chargingHours.text = String(c.charging_awake_hours === undefined ? 4 : c.charging_awake_hours)
        activeSuspend.checked = c.active_suspend !== false
        graceSeconds.text = String(c.suspend_grace_seconds || 20)
        minRefresh.text = String(c.minimum_refresh_seconds || 60)
        batterySaver.checked = (c.battery_saver_percent || 0) > 0
        fitMode.currentIndex = c.fit_mode === "fill" ? 1 : (c.fit_mode === "stretch" ? 2 : 0)
        orientation.currentIndex = c.orientation === "portrait" ? 1 : (c.orientation === "landscape" ? 2 : 0)
        invertMode.checked = !!c.invert
        ditherMode.checked = c.dither === "auto"
        useSystemBrightness.checked = !!c.use_system_brightness
        settingsUseSystemBrightness.checked = !!c.use_system_brightness
        settingsBrightness.value = c.brightness_percent === undefined ? 50 : c.brightness_percent
        brightness.value = settingsBrightness.value
        restoreBrightness.checked = c.restore_brightness_on_exit !== false
        startCached.checked = c.start_with_cache_offline !== false
        forwardLogs.checked = c.forward_logs !== false
        logLevel.currentIndex = c.logging_level === "debug" ? 1 : (c.logging_level === "warning" ? 2 : 0)
        updateCheck.checked = !!c.update_check
    }
    function dismissKeyboard() {
        // Moving focus off the field is what closes the panel; the explicit
        // hide covers input methods that leave it up until they are asked.
        settingsFocusSink.forceActiveFocus()
        // qmllint disable missing-property
        Qt.inputMethod.hide()
        // qmllint enable missing-property
    }
    function requestNativeFullRefresh() {
        // AppLoad owns the framebuffer controller above this loaded component.
        // Its signal is the same full-panel refresh used by the five-finger
        // cleanup gesture. Locate it without depending on private object IDs.
        var cursor = root.parent
        for (var depth = 0; cursor && depth < 8; ++depth) {
            var children = cursor.children || []
            for (var i = 0; i < children.length; ++i) {
                var candidate = children[i]
                if (candidate && candidate.requestFullRefresh !== undefined
                        && candidate.refreshMode !== undefined) {
                    candidate.requestFullRefresh()
                    return true
                }
            }
            cursor = cursor.parent
        }
        return false
    }
    function cleanScreen() { panelRefreshDelay.restart() }
    function fallbackCleanScreen() {
        cleaningPhase = 1
        cleaningFlashTimer.restart()
    }
    function formatTestHours(hours) {
        if (hours === undefined || hours === null || !isFinite(hours)) return "calculating…"
        if (hours < 1) return Math.max(0, Math.round(hours * 60)) + " minutes"
        if (hours < 48) return hours.toFixed(1) + " hours"
        return (hours / 24).toFixed(1) + " days"
    }
    function formatTime(value) {
        if (!value) return ""
        return new Date(value).toLocaleString(Qt.locale(), Locale.ShortFormat)
    }
    function humanSeconds(s) {
        if (s === undefined || s === null) return ""
        if (s < 90) return s + " s"
        if (s < 5400) return Math.round(s / 60) + " min"
        return (s / 3600).toFixed(1) + " h"
    }
    function powerSummary() {
        var s = appState
        var out = s.sleep_planned ? "Sleeps between refreshes" : "Staying awake"
        if (s.power_reason) out += " (" + s.power_reason + ")"
        if (s.next_refresh) out += "\nNext refresh " + formatTime(s.next_refresh)
        if (s.suspend_at) out += "\nTablet sleeps at " + formatTime(s.suspend_at) + " unless you touch the screen"
        if (s.wake_alarm_error) out += "\nWake alarm problem: " + s.wake_alarm_error
        return out
    }
    function pairingSummary() {
        var s = appState
        if (phase === "unconfigured") return "Not set up yet. Enter the Tesserae server address below."
        if (phase === "paired") {
            if (s.renderer_mismatch) return "Paired as " + (appConfig.device_id || "?") + ", but " + s.renderer_mismatch + "."
            var t = "Paired as " + (appConfig.device_id || "?") + " (announced kind " + (s.paired_kind || "?") + ")"
            if (s.kind_fallback) t += "\nThe server does not know the " + s.kind + " hardware entry, so a generic kind is in use. Install the entry from the README to get the right renderer; the app moves over automatically."
            return t
        }
        var msg = "Waiting for you to click Register in Tesserae: Settings → Devices → Discovered.\nDevice id " + (appConfig.device_id || s.default_device_id || "?") + " · MAC " + (s.detected_mac || "unknown")
        if (s.pairing_error) msg += "\nLast error: " + s.pairing_error
        return msg
    }
    function serverSummary() {
        var s = appState
        if (!s.server_config) return "No schedule received from the server yet."
        var c = s.server_config
        var out = "Server sleep interval " + humanSeconds(c.sleep_interval_s)
        if (c.always_on) out += " · always on, polling every " + humanSeconds(c.awake_poll_s)
        if (s.next_poll_s) out += "\nServer asked for the next poll in " + humanSeconds(s.next_poll_s)
        if (s.wake_at) out += " (synchronized wake)"
        if (s.local_time) out += "\nServer local time " + s.local_time + (s.tz ? " (" + s.tz + ")" : "")
        if (s.rotation) out += "\nRotation " + s.rotation.rotation_id + " step " + (s.rotation.step_index + 1) + " of " + s.rotation.step_count
        return out
    }
    function frameSummary() {
        var f = appState.frame
        if (!f) return "No frame received yet."
        return "Last frame " + (f.render_id || "?") + " · " + (f.format || "?") + " " + f.width + "x" + f.height + " · renderer " + (f.renderer_id || "?")
    }
    function loadBrightnessSchedule() {
        var source = appConfig.brightness_schedule || []
        var slots = []
        for (var i = 0; i < 336; ++i) {
            var value = i < source.length ? Number(source[i]) : -1
            slots.push(value >= 0 && value <= 100 ? Math.round(value) : -1)
        }
        scheduleSlots = slots
        scheduleEnabled.checked = !!appConfig.brightness_schedule_enabled
        scheduleDirty = false
        scheduleStartDay = scheduleEndDay = scheduleStartSlot = scheduleEndSlot = -1
    }
    function notifyActivity() {
        endpoint.sendMessage(20, JSON.stringify({busy: controlsVisible || settingsVisible || brightnessScheduleVisible || diagnosticsPopup.visible}))
    }
    function showBrightnessSchedule(show) {
        dismissKeyboard()
        if (show) loadBrightnessSchedule()
        brightnessScheduleVisible = show
        controlsVisible = false
        settingsVisible = false
        cleanScreen()
        notifyActivity()
    }
    function scheduleTime(slot) {
        if (slot >= 48) return "24:00"
        var hour = Math.floor(slot / 2)
        return (hour < 10 ? "0" : "") + hour + (slot % 2 ? ":30" : ":00")
    }
    function selectedFirstDay() { return Math.min(scheduleStartDay, scheduleEndDay) }
    function selectedLastDay() { return Math.max(scheduleStartDay, scheduleEndDay) }
    function selectedFirstSlot() { return Math.min(scheduleStartSlot, scheduleEndSlot) }
    function selectedLastSlot() { return Math.max(scheduleStartSlot, scheduleEndSlot) }
    function scheduleCellSelected(day, slot) {
        if (scheduleStartDay < 0 || scheduleStartSlot < 0) return false
        return day >= selectedFirstDay() && day <= selectedLastDay()
                && slot >= selectedFirstSlot() && slot <= selectedLastSlot()
    }
    function scheduleDayRange() {
        if (scheduleStartDay < 0) return "No days selected"
        var first = selectedFirstDay(), last = selectedLastDay()
        return first === last ? scheduleDayNames[first] : scheduleDayNames[first] + "–" + scheduleDayNames[last]
    }
    function scheduleSelectionSummary() {
        if (scheduleStartDay < 0 || scheduleStartSlot < 0) return "Drag across the grid to select days and times"
        return scheduleDayRange() + "  ·  " + scheduleTime(selectedFirstSlot()) + "–"
                + scheduleTime(selectedLastSlot() + 1) + "  ·  "
                + (scheduleSelectionUsesDefault() ? "using default brightness" : "setting " + Math.round(scheduleBrightness.value) + "%")
    }
    function scheduleSelectionUsesDefault() {
        if (scheduleStartDay < 0 || scheduleStartSlot < 0) return false
        for (var slot = selectedFirstSlot(); slot <= selectedLastSlot(); ++slot) {
            for (var day = selectedFirstDay(); day <= selectedLastDay(); ++day) {
                if (scheduleSlots[slot * 7 + day] >= 0) return false
            }
        }
        return true
    }
    function scheduleSlotColor(percent) {
        if (percent === undefined || percent < 0) return "#f7f5ef"
        if (percent <= 20) return "#3b3b3b"
        if (percent <= 40) return "#686868"
        if (percent <= 60) return "#929292"
        if (percent <= 80) return "#bcbcbc"
        return "#dedede"
    }
    function beginScheduleSelection(x, y) {
        var day = Math.max(0, Math.min(6, Math.floor(x / (scheduleGrid.width / 7))))
        var slot = Math.max(0, Math.min(47, Math.floor(y / (scheduleGrid.height / 48))))
        scheduleStartDay = scheduleEndDay = day
        scheduleStartSlot = scheduleEndSlot = slot
        var existing = scheduleSlots[slot * 7 + day]
        scheduleBrightness.value = existing >= 0 ? existing : (appConfig.brightness_percent === undefined ? 50 : appConfig.brightness_percent)
    }
    function extendScheduleSelection(x, y) {
        scheduleEndDay = Math.max(0, Math.min(6, Math.floor(x / (scheduleGrid.width / 7))))
        scheduleEndSlot = Math.max(0, Math.min(47, Math.floor(y / (scheduleGrid.height / 48))))
        scheduleRefreshDelay.restart()
    }
    function applyBrightnessToSelection(percent) {
        if (scheduleStartDay < 0 || scheduleStartSlot < 0) return
        var slots = scheduleSlots.slice(0)
        for (var slot = selectedFirstSlot(); slot <= selectedLastSlot(); ++slot) {
            for (var day = selectedFirstDay(); day <= selectedLastDay(); ++day) {
                slots[slot * 7 + day] = Math.max(0, Math.min(100, Math.round(percent)))
            }
        }
        scheduleSlots = slots
        scheduleDirty = true
        scheduleRefreshDelay.restart()
    }
    function clearBrightnessSelection() {
        if (scheduleStartDay < 0 || scheduleStartSlot < 0) return
        var slots = scheduleSlots.slice(0)
        for (var slot = selectedFirstSlot(); slot <= selectedLastSlot(); ++slot) {
            for (var day = selectedFirstDay(); day <= selectedLastDay(); ++day) slots[slot * 7 + day] = -1
        }
        scheduleSlots = slots
        scheduleDirty = true
        scheduleRefreshDelay.restart()
    }
    function showControls(show) {
        dismissKeyboard()
        controlsVisible = show
        if (show) { settingsVisible = false; brightnessScheduleVisible = false }
        cleanScreen()
        notifyActivity()
    }
    function showSettings(show) {
        dismissKeyboard()
        if (show) configureFields()
        settingsVisible = show
        controlsVisible = false
        brightnessScheduleVisible = false
        cleanScreen()
        notifyActivity()
    }
    Timer { id: scheduleRefreshDelay; interval: 320; onTriggered: root.cleanScreen() }

    Timer {
        id: panelRefreshDelay
        interval: 140
        onTriggered: {
            if (!root.requestNativeFullRefresh()) root.fallbackCleanScreen()
        }
    }
    Timer {
        id: cleaningFlashTimer
        interval: 220
        repeat: true
        onTriggered: {
            if (root.cleaningPhase === 1) {
                root.cleaningPhase = 2
            } else {
                root.cleaningPhase = 0
                stop()
            }
        }
    }

    AppLoad {
        id: endpoint
        applicationID: "tesserae.remarkable"
        onMessageReceived: function(type, contents) {
            var data = {}
            try { data = JSON.parse(contents || "{}") } catch (e) { root.statusText = "Invalid backend message"; return }
            if (type === 101) { root.applyState(data); if (!root.initialized) { root.configureFields(); root.initialized = true } }
            else if (type === 102) {
                root.dashboardSource = data.path
                root.dashboardAvailable = true
                panelRefreshDelay.restart()
                root.offline = !!data.cached
            } else if (type === 103) { root.statusText = data.message || ""; root.offline = false }
            else if (type === 104) { root.statusText = data.message || "Error"; root.offline = true }
            else if (type === 105) {
                historyModel.clear()
                if (Array.isArray(data)) {
                    for (var i=0; i<data.length; ++i) historyModel.append(data[i])
                }
            }
            else if (type === 106) { testResult.text = data.message || ""; testResult.color = data.ok ? "#124e2c" : "#7a1515" }
            else if (type === 107) { diagnosticsText.text = JSON.stringify(data, null, 2) }
            else if (type === 108) { root.batteryTest = data; batteryChart.requestPaint() }
        }
    }

    Component.onCompleted: endpoint.sendMessage(1, "")
    Connections {
        target: Qt.application
        function onStateChanged() {
            // qmllint disable missing-property
            if (Qt.application.state === Qt.ApplicationActive) {
                root.dismissKeyboard()
                root.controlsVisible = false
                root.settingsVisible = false
                root.brightnessScheduleVisible = false
                diagnosticsPopup.close()
                root.cleanScreen()
                root.notifyActivity()
                endpoint.sendMessage(10, "")
            }
            // qmllint enable missing-property
        }
    }

    // "Auto" turns a landscape frame onto the portrait panel; the explicit
    // settings force one way or the other.
    property bool landscapeFrame: dashboard.status === Image.Ready && dashboard.sourceSize.width > dashboard.sourceSize.height
    property bool showLandscape: root.appConfig.orientation === "landscape"
                                 || (root.appConfig.orientation !== "portrait" && root.landscapeFrame && root.width < root.height)

    Item {
        id: displayArea
        anchors.centerIn: parent
        width: root.showLandscape ? root.height : root.width
        height: root.showLandscape ? root.width : root.height
        rotation: root.showLandscape ? 90 : 0

        Image {
            id: dashboard
            anchors.fill: parent
            source: root.dashboardSource
            fillMode: root.fitValue()
            smooth: true
            mipmap: true
            cache: false
            asynchronous: true
        }
    }

    // Any touch on the dashboard counts as activity and postpones the sleep.
    MouseArea {
        anchors.fill: parent
        z: 1
        onPressed: function(mouse) { endpoint.sendMessage(20, JSON.stringify({busy: false})); mouse.accepted = false }
    }

    Rectangle {
        visible: !root.dashboardAvailable
        anchors.centerIn: parent
        width: Math.min(parent.width * 0.86, 1100)
        height: placeholderColumn.implicitHeight + 80
        color: "#f5f3ec"
        border.width: 3
        radius: 12
        Column {
            id: placeholderColumn
            anchors.centerIn: parent
            width: parent.width - 80
            spacing: 26
            Text { anchors.horizontalCenter: parent.horizontalCenter; text: "Tesserae"; font.pixelSize: 80; font.bold: true; color: "#111" }
            Text {
                width: parent.width; horizontalAlignment: Text.AlignHCenter; wrapMode: Text.Wrap; font.pixelSize: 28; color: "#333"
                text: root.phase === "unconfigured" ? "Tap the top-right corner, open Settings and enter your Tesserae server address."
                      : (root.phase === "paired"
                         ? (root.appState.no_frame ? "Paired. In Tesserae, bind a dashboard to this device and press Send." : "Waiting for the first frame…")
                         : "Waiting for Register in Tesserae\nSettings → Devices → Discovered")
            }
            Text {
                visible: root.phase === "discovering"
                width: parent.width; horizontalAlignment: Text.AlignHCenter; wrapMode: Text.Wrap; font.pixelSize: 24; color: "#333"
                text: "Device id  " + (root.appConfig.device_id || root.appState.default_device_id || "?")
                      + "\nMAC  " + (root.appState.detected_mac || "unknown")
                      + "\nOr type a 6-digit pairing code from Tesserae in Settings."
            }
            Text {
                visible: root.statusText !== ""
                width: parent.width; horizontalAlignment: Text.AlignHCenter; wrapMode: Text.Wrap; font.pixelSize: 22; color: root.offline ? "#7a1515" : "#555"
                text: root.statusText
            }
        }
    }

    Rectangle {
        anchors.right: parent.right; anchors.top: parent.top; width: 112; height: 112
        z: 2
        color: root.controlsVisible ? "#dddddd" : "transparent"; opacity: root.controlsVisible ? 1 : 0.15
        Text { anchors.centerIn: parent; text: "Menu"; font.pixelSize: 18; font.bold: true; color: "#111" }
        MouseArea { anchors.fill: parent; onClicked: root.showControls(!root.controlsVisible) }
    }

    Item {
        anchors.left: parent.left; anchors.top: parent.top; width: 120; height: 120
        z: 2
        MouseArea {
            anchors.fill: parent
            onPressed: fallbackExit.start()
            onReleased: fallbackExit.stop()
            onCanceled: fallbackExit.stop()
        }
        Timer { id: fallbackExit; interval: 2000; onTriggered: root.close() }
    }

    Rectangle {
        id: statusBadge
        visible: root.statusText !== "" && !root.controlsVisible && !root.settingsVisible && root.dashboardAvailable
        z: 2
        anchors.left: parent.left; anchors.bottom: parent.bottom; anchors.margins: 18
        width: Math.min(statusLabel.implicitWidth + 34, parent.width * 0.72); height: 54
        color: root.offline ? "#f1d8d0" : "#eceae3"; border.width: 2; radius: 8; opacity: 0.93
        Text { id: statusLabel; anchors.centerIn: parent; text: root.statusText; elide: Text.ElideRight; width: parent.width - 24; font.pixelSize: 20; color: "#222" }
    }

    Rectangle {
        id: controls
        visible: root.controlsVisible
        z: 5
        anchors.right: parent.right; anchors.top: parent.top; anchors.bottom: parent.bottom
        width: Math.min(parent.width * 0.78, 840)
        color: "#f4f2eb"; border.width: 3

        Flickable {
            anchors.fill: parent; anchors.margins: 28; contentHeight: controlColumn.implicitHeight; clip: true
            Column {
                id: controlColumn; width: parent.width; spacing: 22
                Row {
                    width: parent.width
                    Text { text: "Tesserae"; font.pixelSize: 38; font.bold: true; width: parent.width - 100 }
                    Button { text: "×"; width: 84; height: 70; font.pixelSize: 34; onClicked: root.showControls(false) }
                }
                Text { text: root.statusText; width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 23; color: root.offline ? "#7a1515" : "#222" }
                Row {
                    width: parent.width; spacing: 30
                    Text { text: "Battery  " + (root.appState.battery_percent >= 0 ? root.appState.battery_percent + "%" : "unavailable") + (root.appState.charging ? " (charging)" : ""); font.pixelSize: 23; font.bold: true }
                    Text { text: "Last refresh  " + (root.appState.last_refresh ? root.formatTime(root.appState.last_refresh) : "never"); font.pixelSize: 23; font.bold: true }
                }
                Text { width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 21; color: "#333"; text: root.powerSummary() }
                Text { visible: !!root.appState.renderer_mismatch; width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 21; color: "#7a1515"; text: "Renderer mismatch: " + root.appState.renderer_mismatch }
                Text {
                    visible: !!root.appState.battery_saving
                    width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 21; color: "#7a4a12"
                    text: "Battery saver is active. Refreshes are less frequent until you charge the tablet."
                }
                Text { visible: root.hasFrontlight; text: "Brightness  " + Math.round(brightness.value) + "%"; font.pixelSize: 28; font.bold: true }
                Slider {
                    id: brightness; visible: root.hasFrontlight; width: parent.width; height: 78; from: 0; to: 100; stepSize: 1
                    enabled: root.appState.brightness !== undefined && !useSystemBrightness.checked
                    onMoved: { settingsBrightness.value = value; brightnessDebounce.restart() }
                }
                Timer { id: brightnessDebounce; interval: 250; onTriggered: endpoint.sendMessage(6, JSON.stringify({percent:Math.round(brightness.value)})) }
                CheckBox { id: useSystemBrightness; visible: root.hasFrontlight; text: "Use system brightness"; font.pixelSize: 24; onClicked: { settingsUseSystemBrightness.checked = checked; endpoint.sendMessage(13, JSON.stringify({use_system_brightness:checked})) } }
                Button {
                    visible: root.hasFrontlight
                    text: root.appState.brightness_schedule_active
                          ? "Brightness schedule  ·  now " + root.appState.scheduled_brightness_percent + "%"
                          : "Brightness schedule"
                    width: parent.width; height: 82; font.pixelSize: 25; font.bold: true
                    enabled: root.appState.brightness !== undefined
                    onClicked: root.showBrightnessSchedule(true)
                }
                Row {
                    spacing: 14
                    Button { text: "Refresh now"; width: 220; height: 78; font.pixelSize: 23; onClicked: endpoint.sendMessage(4, "") }
                    Button { text: "Fetch latest"; width: 220; height: 78; font.pixelSize: 23; onClicked: endpoint.sendMessage(5, "") }
                    Button { text: "Previous"; width: 180; height: 78; font.pixelSize: 23; onClicked: endpoint.sendMessage(12, "") }
                }
                Row {
                    spacing: 14
                    Button { text: "Sleep now"; width: 220; height: 78; font.pixelSize: 23; enabled: root.paired && !!root.appState.suspend_available; onClicked: { root.showControls(false); endpoint.sendMessage(21, "") } }
                    CheckBox { text: "Dark / invert image"; checked: !!root.appConfig.invert; font.pixelSize: 24; anchors.verticalCenter: parent.verticalCenter; onClicked: endpoint.sendMessage(13, JSON.stringify({invert:checked})) }
                }
                Row {
                    spacing: 14
                    Button { text: "Settings"; width: 220; height: 78; font.pixelSize: 23; onClicked: root.showSettings(true) }
                    Button { text: "Diagnostics"; width: 220; height: 78; font.pixelSize: 23; onClicked: { root.cleanScreen(); endpoint.sendMessage(8, ""); diagnosticsPopup.open(); root.notifyActivity() } }
                }
                Button { text: "Return to reMarkable"; width: parent.width; height: 92; font.pixelSize: 27; font.bold: true; onClicked: root.close() }
                Text { text: "History"; font.pixelSize: 28; font.bold: true }
                Repeater {
                    model: historyModel
                    Rectangle {
                        id: historyEntry
                        required property int index
                        required property var model
                        width: controlColumn.width; height: 66; color: historyEntry.index % 2 ? "#e5e2da" : "#efede6"
                        Text { anchors.fill: parent; anchors.margins: 10; verticalAlignment: Text.AlignVCenter; elide: Text.ElideRight; font.pixelSize: 18; text: (historyEntry.model.ok ? "OK  " : "FAIL  ") + root.formatTime(historyEntry.model.at) + " | " + historyEntry.model.action + " | " + historyEntry.model.detail }
                    }
                }
                Text { text: "Fallback exit: hold the upper-left corner for 2 seconds."; font.pixelSize: 20; color: "#444"; wrapMode: Text.Wrap; width: parent.width }
            }
        }
    }

    Rectangle {
        id: settings
        visible: root.settingsVisible
        z: 5
        anchors.fill: parent; color: "#f4f2eb"; border.width: 3
        // Somewhere for focus to go when the keyboard is dismissed. Nothing
        // else on this page accepts it without also being a control the tap
        // would then operate.
        Item { id: settingsFocusSink }
        Flickable {
            anchors.fill: parent; anchors.margins: 34; contentHeight: settingsColumn.implicitHeight + 40; clip: true
            Column {
                id: settingsColumn; width: parent.width; spacing: 18
                Row { width: parent.width; Text { text: "Tesserae setup & settings"; font.pixelSize: 38; font.bold: true; width: parent.width - 120 } Button { text: "×"; width: 84; height: 70; font.pixelSize: 34; onClicked: root.showSettings(false) } }

                Text { text: "Server and pairing"; font.pixelSize: 28; font.bold: true }
                Text { text: "Address of your Tesserae server, for example http://192.168.1.4:8765 or http://tesserae.local:8765. Plain http is fine on your own network."; font.pixelSize: 20; width: parent.width; wrapMode: Text.Wrap; color: "#444" }
                TextField { id: serverURL; width: parent.width; height: 68; placeholderText: "http://tesserae.local:8765"; font.pixelSize: 23; inputMethodHints: Qt.ImhUrlCharactersOnly | Qt.ImhNoAutoUppercase; onAccepted: root.dismissKeyboard() }
                CheckBox { id: allowInsecure; text: "Allow plain HTTP to any host (not only my local network)"; font.pixelSize: 21 }
                Row { spacing: 18; width: parent.width
                    Text { text: "Device id"; width: 200; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter }
                    TextField { id: deviceID; width: parent.width - 218; height: 64; placeholderText: root.appState.default_device_id || "remarkable2-xxxxxx"; font.pixelSize: 22; inputMethodHints: Qt.ImhNoAutoUppercase | Qt.ImhPreferLowercase; onAccepted: root.dismissKeyboard() }
                }
                Row { spacing: 18; width: parent.width
                    Text { text: "Display name"; width: 200; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter }
                    TextField { id: deviceName; width: parent.width - 218; height: 64; placeholderText: "reMarkable 2"; font.pixelSize: 22; onAccepted: root.dismissKeyboard() }
                }
                Text { width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 20; color: root.appState.pairing_error ? "#7a1515" : "#444"; text: root.pairingSummary() }
                Row { spacing: 14
                    Button { text: "Test connection"; width: 240; height: 74; font.pixelSize: 22; onClicked: { testResult.text = "Testing…"; endpoint.sendMessage(3, JSON.stringify(root.configFromFields())) } }
                    Button { text: "Save"; width: 190; height: 74; font.pixelSize: 22; font.bold: true; onClicked: { endpoint.sendMessage(2, JSON.stringify(root.configFromFields())); root.showSettings(false) } }
                    Button { text: "Forget pairing"; width: 220; height: 74; font.pixelSize: 21; enabled: root.paired; onClicked: endpoint.sendMessage(19, "") }
                }
                Row { spacing: 18; width: parent.width
                    Text { text: "Pairing code"; width: 200; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter }
                    TextField { id: pairingCode; width: 220; height: 64; placeholderText: "6 digits"; font.pixelSize: 22; inputMethodHints: Qt.ImhDigitsOnly; maximumLength: 6; onAccepted: root.dismissKeyboard() }
                    Button { text: "Pair with code"; width: 240; height: 64; font.pixelSize: 21; enabled: pairingCode.text.length === 6 && serverURL.text.length > 0; onClicked: { testResult.text = "Pairing…"; endpoint.sendMessage(2, JSON.stringify(root.configFromFields())); endpoint.sendMessage(18, JSON.stringify({code: pairingCode.text})) } }
                }
                Text { text: "Optional: mint a code in Tesserae under Settings → Devices → Pair new device if you cannot click Register while the tablet announces itself."; font.pixelSize: 19; width: parent.width; wrapMode: Text.Wrap; color: "#444" }
                Text { id: testResult; width: parent.width; font.pixelSize: 21; wrapMode: Text.Wrap }
                Rectangle { width: parent.width; height: 3; color: "#b8b4aa" }

                Text { text: "Power"; font.pixelSize: 28; font.bold: true }
                Text { text: "The server decides how often to refresh (Sleep interval on the device card, schedules and rotations). This decides what the tablet does in between."; font.pixelSize: 20; width: parent.width; wrapMode: Text.Wrap; color: "#444" }
                Row { spacing: 18; width: parent.width
                    Text { text: "Power mode"; width: 200; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter }
                    ComboBox { id: powerMode; width: parent.width - 218; height: 64; model: ["Sleep on battery, stay awake while charging", "Always sleep between refreshes", "Never sleep (mains powered)"]; font.pixelSize: 21 }
                }
                Row { spacing: 18; width: parent.width; visible: powerMode.currentIndex === 0
                    Text { text: "While charging, stay awake for at most"; width: 440; font.pixelSize: 21; anchors.verticalCenter: parent.verticalCenter; wrapMode: Text.Wrap }
                    TextField { id: chargingHours; width: 120; height: 64; inputMethodHints: Qt.ImhDigitsOnly; font.pixelSize: 22; onAccepted: root.dismissKeyboard() }
                    Text { text: "hours (0 = no limit)"; font.pixelSize: 21; anchors.verticalCenter: parent.verticalCenter }
                }
                CheckBox { id: activeSuspend; text: "Put the tablet to sleep after each refresh (wakes on its own for the next one)"; font.pixelSize: 21; enabled: !!root.appState.suspend_available }
                Row { spacing: 18; width: parent.width
                    Text { text: "Seconds to wait before sleeping"; width: 380; font.pixelSize: 21; anchors.verticalCenter: parent.verticalCenter }
                    TextField { id: graceSeconds; width: 140; height: 64; inputMethodHints: Qt.ImhDigitsOnly; font.pixelSize: 22; onAccepted: root.dismissKeyboard() }
                }
                Row { spacing: 18; width: parent.width
                    Text { text: "Never refresh more often than every"; width: 380; font.pixelSize: 21; anchors.verticalCenter: parent.verticalCenter }
                    TextField { id: minRefresh; width: 140; height: 64; inputMethodHints: Qt.ImhDigitsOnly; font.pixelSize: 22; onAccepted: root.dismissKeyboard() }
                    Text { text: "seconds (while sleeping)"; font.pixelSize: 21; anchors.verticalCenter: parent.verticalCenter }
                }
                CheckBox { id: batterySaver; text: "Refresh less often below 20% battery"; font.pixelSize: 22 }
                Text {
                    width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 19; color: root.appState.wake_alarm_error ? "#7a1515" : "#444"
                    text: !root.appState.wake_available
                          ? "This firmware exposes no RTC wake alarm, so the tablet cannot wake itself; it will refresh whenever it is awake."
                          : (root.appState.wake_alarm_error
                             ? "Wake alarm error: " + root.appState.wake_alarm_error
                             : "The dashboard stays on screen while the tablet sleeps. Leave reMarkable's Auto power-off disabled so the tablet can wake for the next refresh. A shutdown or an empty battery still needs a normal power-on.")
                }
                Text { width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 19; color: "#444"; text: root.serverSummary() }
                Rectangle { width: parent.width; height: 3; color: "#b8b4aa" }

                Text { text: "Display"; font.pixelSize: 28; font.bold: true }
                Row { spacing: 18; Text { text: "Image fit"; width: 180; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter } ComboBox { id: fitMode; width: 240; height: 64; model: ["Fit", "Fill", "Stretch"]; font.pixelSize: 22 } Text { text: "Orientation"; width: 180; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter } ComboBox { id: orientation; width: 240; height: 64; model: ["Auto", "Portrait", "Landscape"]; font.pixelSize: 22 } }
                CheckBox { id: invertMode; text: "Dark / invert image"; font.pixelSize: 22 }
                CheckBox { id: ditherMode; text: root.colourPanel ? "Smooth gradients for the colour panel" : "Smooth gradients for the greyscale panel (PNG frames only)"; font.pixelSize: 22 }
                Text { width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 19; color: "#444"; text: root.frameSummary() + "\nFrames the server already dithered for this panel are shown as they arrive; pick the dither on the device card in Tesserae." }
                Text { visible: root.hasFrontlight; text: "Front light  " + Math.round(settingsBrightness.value) + "%"; font.pixelSize: 24; font.bold: true }
                Slider {
                    id: settingsBrightness; visible: root.hasFrontlight; width: parent.width; height: 76; from: 0; to: 100; stepSize: 1
                    enabled: root.appState.brightness !== undefined && !settingsUseSystemBrightness.checked
                    onMoved: { brightness.value = value; settingsBrightnessDebounce.restart() }
                }
                Timer { id: settingsBrightnessDebounce; interval: 250; onTriggered: endpoint.sendMessage(6, JSON.stringify({percent:Math.round(settingsBrightness.value)})) }
                CheckBox {
                    id: settingsUseSystemBrightness; visible: root.hasFrontlight; text: "Use the reMarkable system front-light level"; font.pixelSize: 22
                    onClicked: { useSystemBrightness.checked = checked; endpoint.sendMessage(13, JSON.stringify({use_system_brightness:checked})) }
                }
                CheckBox { id: restoreBrightness; visible: root.hasFrontlight; text: "Restore previous brightness when exiting"; font.pixelSize: 22 }
                CheckBox { id: startCached; text: "Start with the cached screen when offline"; font.pixelSize: 22 }
                Rectangle { width: parent.width; height: 3; color: "#b8b4aa" }

                Text { text: "Battery life test"; font.pixelSize: 28; font.bold: true }
                Text {
                    width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 19; color: "#444"
                    text: "For the best estimate, charge to 100%, unplug the charger, tap Start new test, and leave Tesserae running until at least 10% is used. Plugging in during a test invalidates its projection. Samples survive sleep and app restarts."
                }
                Text {
                    width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 22; font.bold: true
                    text: root.batteryTest.active
                          ? "Running · " + root.batteryTest.current_percent + "% battery"
                          : (root.batteryTest.started_at ? "Stopped · " + root.batteryTest.current_percent + "% battery" : "No test recorded")
                    color: root.batteryTest.active ? "#124e2c" : "#222"
                }
                Text {
                    visible: !!root.batteryTest.started_at; width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 20
                    text: "Elapsed  " + root.formatTestHours(root.batteryTest.elapsed_hours)
                          + "    Used  " + root.batteryTest.percent_used + "%"
                          + "    Refreshes  " + root.batteryTest.refresh_count
                          + "    Wakes  " + root.batteryTest.wake_count
                }
                Text {
                    visible: !!root.batteryTest.started_at; width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 22; font.bold: true
                    text: root.batteryTest.charging_observed
                          ? "Charging was detected during this test. Unplug, reset the data, and start a new test."
                          : root.batteryTest.estimate_available
                          ? "Projected total battery life  " + root.formatTestHours(root.batteryTest.projected_total_hours)
                            + "  ·  about " + root.formatTestHours(root.batteryTest.projected_remaining_hours) + " remaining"
                          : "Projection begins after the battery drops at least 10%."
                }
                Canvas {
                    id: batteryChart
                    visible: root.batteryTest.samples && root.batteryTest.samples.length > 1
                    width: parent.width; height: visible ? 230 : 0
                    onWidthChanged: requestPaint()
                    onPaint: {
                        var ctx = getContext("2d")
                        ctx.clearRect(0, 0, width, height)
                        ctx.fillStyle = "#eeece5"
                        ctx.fillRect(0, 0, width, height)
                        var samples = root.batteryTest.samples || []
                        if (samples.length < 2) return
                        var left = 54, right = width - 18, top = 18, bottom = height - 38
                        ctx.strokeStyle = "#77736b"; ctx.lineWidth = 2
                        ctx.beginPath(); ctx.moveTo(left, top); ctx.lineTo(left, bottom); ctx.lineTo(right, bottom); ctx.stroke()
                        var first = new Date(samples[0].at).getTime()
                        var last = new Date(samples[samples.length - 1].at).getTime()
                        if (last <= first) last = first + 1
                        ctx.strokeStyle = "#111111"; ctx.lineWidth = 4; ctx.beginPath()
                        for (var i = 0; i < samples.length; ++i) {
                            var x = left + (new Date(samples[i].at).getTime() - first) * (right - left) / (last - first)
                            var y = bottom - Math.max(0, Math.min(100, samples[i].percent)) * (bottom - top) / 100
                            if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y)
                        }
                        ctx.stroke()
                        ctx.fillStyle = "#222222"; ctx.font = "18px sans-serif"
                        ctx.fillText("100%", 2, top + 7); ctx.fillText("0%", 18, bottom + 7)
                        ctx.fillText("start", left, height - 10); ctx.fillText("now", right - 34, height - 10)
                    }
                }
                Row {
                    spacing: 14
                    Button { text: "Start new test"; width: 240; height: 76; font.pixelSize: 21; enabled: !root.batteryTest.active && root.appState.battery_percent >= 0; onClicked: endpoint.sendMessage(14, "") }
                    Button { text: "Stop"; width: 160; height: 76; font.pixelSize: 21; enabled: !!root.batteryTest.active; onClicked: endpoint.sendMessage(15, "") }
                    Button { text: "Reset data"; width: 190; height: 76; font.pixelSize: 21; enabled: !!root.batteryTest.started_at; onClicked: endpoint.sendMessage(16, "") }
                }
                Rectangle { width: parent.width; height: 3; color: "#b8b4aa" }

                Text { text: "Logging and updates"; font.pixelSize: 28; font.bold: true }
                CheckBox { id: forwardLogs; text: "Report errors to Tesserae (Settings → Events)"; font.pixelSize: 22 }
                Row { spacing: 18; Text { text: "Logging"; width: 180; font.pixelSize: 22; anchors.verticalCenter: parent.verticalCenter } ComboBox { id: logLevel; width: 240; height: 64; model: ["Info", "Debug", "Warning"]; font.pixelSize: 22 } }
                CheckBox { id: updateCheck; text: "Check GitHub for a newer version once a day"; font.pixelSize: 22 }
                Text {
                    width: parent.width; wrapMode: Text.Wrap; font.pixelSize: 19
                    color: root.appState.update && root.appState.update.update_available ? "#7a4a12" : "#444"
                    text: !updateCheck.checked
                          ? "Off by default. This is the only request the app makes to a server other than your Tesserae."
                          : (root.appState.update
                             ? (root.appState.update.update_available
                                ? "Version " + root.appState.update.latest_version + " is available. Install it from a computer; the tablet does not update itself."
                                : "You are on the newest published version.")
                             : "Checked once a day.")
                }
                Row { spacing: 14
                    Button { text: "Save"; width: 190; height: 78; font.pixelSize: 22; font.bold: true; onClicked: { endpoint.sendMessage(2, JSON.stringify(root.configFromFields())); root.showSettings(false) } }
                    Button { text: "Clear cache"; width: 190; height: 78; font.pixelSize: 22; onClicked: endpoint.sendMessage(7, "") }
                    Button { text: "Reset settings"; width: 220; height: 78; font.pixelSize: 22; onClicked: endpoint.sendMessage(11, "") }
                }
                Text { text: "Version " + (root.appState.version || "?") + " · " + (root.appState.device ? root.appState.device.name : "") + "\nSettings: /home/root/.config/tesserae-remarkable/config.json\nLogs: /home/root/.local/share/tesserae-remarkable/tesserae.log"; font.pixelSize: 19; width: parent.width; wrapMode: Text.Wrap; color: "#444" }
            }
        }
        // Declared after the Flickable so it stays above the scrolling content,
        // and anchored to the top so the keyboard itself cannot cover it. A
        // MouseArea rather than a Button: a Button takes focus when pressed,
        // which would clear keyboardVisible and hide this control mid-tap.
        Rectangle {
            visible: root.keyboardVisible
            anchors.top: parent.top; anchors.topMargin: 34
            anchors.right: parent.right; anchors.rightMargin: 170
            width: 260; height: 70; radius: 8
            color: "#e2dfd7"; border.width: 2
            Text { anchors.centerIn: parent; text: "Hide keyboard"; font.pixelSize: 23; font.bold: true; color: "#111" }
            MouseArea { anchors.fill: parent; onClicked: root.dismissKeyboard() }
        }
    }

    Rectangle {
        id: brightnessSchedule
        visible: root.brightnessScheduleVisible
        anchors.fill: parent
        z: 20
        color: "#f4f2eb"
        border.width: 3

        Row {
            id: scheduleHeader
            anchors.left: parent.left; anchors.right: parent.right; anchors.top: parent.top
            anchors.margins: 28
            height: 72
            Text {
                text: "Weekly brightness schedule"
                width: parent.width - 190; anchors.verticalCenter: parent.verticalCenter
                font.pixelSize: 38; font.bold: true
            }
            Button {
                text: "Back"; width: 180; height: 68; font.pixelSize: 23
                onClicked: { root.showBrightnessSchedule(false); root.showControls(true) }
            }
        }

        Text {
            id: scheduleHelp
            anchors.left: parent.left; anchors.right: parent.right; anchors.top: scheduleHeader.bottom
            anchors.leftMargin: 28; anchors.rightMargin: 28
            height: 52; verticalAlignment: Text.AlignVCenter
            text: "Drag across half-hour cells, then use the brightness bar below. The week starts on Monday."
            font.pixelSize: 21; wrapMode: Text.Wrap; color: "#333"
        }

        CheckBox {
            id: scheduleEnabled
            anchors.left: parent.left; anchors.top: scheduleHelp.bottom; anchors.leftMargin: 24
            height: 62
            text: "Use this weekly schedule (turns off system brightness)"
            font.pixelSize: 23
            enabled: root.appState.brightness !== undefined
            onClicked: { root.scheduleDirty = true; scheduleRefreshDelay.restart() }
        }

        Row {
            id: scheduleDayHeader
            anchors.left: parent.left; anchors.right: parent.right; anchors.top: scheduleEnabled.bottom
            anchors.leftMargin: 24; anchors.rightMargin: 24
            height: 50
            Item { width: 92; height: parent.height }
            Repeater {
                model: 7
                Rectangle {
                    id: scheduleDayCell
                    required property int index
                    width: (scheduleDayHeader.width - 92) / 7; height: scheduleDayHeader.height
                    color: index % 2 ? "#e4e1d9" : "#ece9e1"
                    border.width: 1; border.color: "#77736b"
                    Text {
                        anchors.centerIn: parent
                        text: root.scheduleDayNames[scheduleDayCell.index]
                        font.pixelSize: Math.max(15, Math.min(21, parent.width / 5.2)); font.bold: true
                    }
                }
            }
        }

        Row {
            id: scheduleBody
            anchors.left: parent.left; anchors.right: parent.right
            anchors.top: scheduleDayHeader.bottom; anchors.bottom: scheduleFooter.top
            anchors.leftMargin: 24; anchors.rightMargin: 24; anchors.bottomMargin: 12

            Column {
                width: 92; height: parent.height
                Repeater {
                    model: 48
                    Rectangle {
                        id: scheduleTimeCell
                        required property int index
                        width: 92; height: scheduleBody.height / 48
                        color: index % 2 ? "#e7e4dc" : "#efede6"
                        border.width: 1; border.color: index % 2 ? "#c3beb3" : "#77736b"
                        Text {
                            anchors.right: parent.right; anchors.rightMargin: 8; anchors.verticalCenter: parent.verticalCenter
                            text: scheduleTimeCell.index % 2 === 0 ? root.scheduleTime(scheduleTimeCell.index) : ""
                            font.pixelSize: Math.max(11, Math.min(17, parent.height * 0.62)); color: "#333"
                        }
                    }
                }
            }

            Item {
                id: scheduleGridContainer
                width: parent.width - 92; height: parent.height
                Grid {
                    id: scheduleGrid
                    anchors.fill: parent
                    columns: 7
                    Repeater {
                        model: 336
                        Rectangle {
                            id: scheduleCell
                            required property int index
                            property int day: index % 7
                            property int slot: Math.floor(index / 7)
                            property bool selected: root.scheduleCellSelected(day, slot)
                            width: scheduleGrid.width / 7; height: scheduleGrid.height / 48
                            color: selected ? "#171717" : root.scheduleSlotColor(root.scheduleSlots[index])
                            border.width: selected ? 3 : (slot % 2 === 0 ? 2 : 1)
                            border.color: selected ? "#000000" : (slot % 2 === 0 ? "#77736b" : "#b9b4a9")
                        }
                    }
                }
                MouseArea {
                    anchors.fill: parent
                    preventStealing: true
                    enabled: scheduleEnabled.checked
                    onPressed: function(mouse) { root.beginScheduleSelection(mouse.x, mouse.y) }
                    onPositionChanged: function(mouse) { if (pressed) root.extendScheduleSelection(mouse.x, mouse.y) }
                    onReleased: {
                        root.applyBrightnessToSelection(scheduleBrightness.value)
                        scheduleRefreshDelay.restart()
                    }
                    onCanceled: scheduleRefreshDelay.restart()
                }
            }
        }

        Column {
            id: scheduleFooter
            anchors.left: parent.left; anchors.right: parent.right; anchors.bottom: parent.bottom
            anchors.leftMargin: 28; anchors.rightMargin: 28; anchors.bottomMargin: 24
            height: 262; spacing: 6
            Text {
                width: parent.width; height: 38
                text: root.scheduleSelectionSummary()
                font.pixelSize: 25; font.bold: true; elide: Text.ElideRight
            }
            Text {
                width: parent.width; height: 32
                text: "White uses the default brightness; darker cells are lower and lighter gray cells are higher."
                font.pixelSize: 18; color: "#444"
            }
            Row {
                width: parent.width; height: 72; spacing: 18
                Text {
                    text: Math.round(scheduleBrightness.value) + "%"
                    width: 92; anchors.verticalCenter: parent.verticalCenter
                    font.pixelSize: 30; font.bold: true
                }
                Slider {
                    id: scheduleBrightness
                    width: parent.width - 110; height: parent.height
                    from: 0; to: 100; stepSize: 1
                    enabled: scheduleEnabled.checked && root.scheduleStartDay >= 0
                    value: 50
                    onMoved: root.applyBrightnessToSelection(value)
                }
            }
            Row {
                width: parent.width; height: 82; spacing: 14
                Button {
                    text: "Use default for selection"; width: Math.min(300, (parent.width - 28) * 0.36)
                    height: parent.height; font.pixelSize: 20
                    enabled: scheduleEnabled.checked && root.scheduleStartDay >= 0
                    onClicked: root.clearBrightnessSelection()
                }
                Button {
                    text: "Discard"; width: Math.min(190, (parent.width - 28) * 0.24)
                    height: parent.height; font.pixelSize: 21
                    onClicked: { root.showBrightnessSchedule(false); root.showControls(true) }
                }
                Button {
                    text: root.scheduleDirty ? "Save schedule" : "Saved"
                    width: parent.width - 28 - Math.min(300, (parent.width - 28) * 0.36) - Math.min(190, (parent.width - 28) * 0.24)
                    height: parent.height; font.pixelSize: 22; font.bold: true
                    enabled: root.scheduleDirty
                    onClicked: {
                        endpoint.sendMessage(17, JSON.stringify({enabled:scheduleEnabled.checked, slots:root.scheduleSlots}))
                        root.showBrightnessSchedule(false)
                        root.showControls(true)
                    }
                }
            }
        }
    }

    Popup {
        id: diagnosticsPopup; modal: true; focus: true; x: root.width*0.08; y: root.height*0.08; width: root.width*0.84; height: root.height*0.84
        onClosed: { root.cleanScreen(); root.notifyActivity() }
        background: Rectangle { color: "#f4f2eb"; border.width: 3 }
        contentItem: Column { spacing: 12; Text { text: "Diagnostics"; font.pixelSize: 30; font.bold: true } ScrollView { width: parent.width; height: parent.height - 100; TextArea { id: diagnosticsText; readOnly: true; wrapMode: Text.Wrap; font.pixelSize: 17 } } Button { text: "Close"; width: 180; height: 64; onClicked: diagnosticsPopup.close() } }
    }

    Rectangle {
        anchors.fill: parent
        z: 10000
        visible: root.cleaningPhase !== 0
        color: root.cleaningPhase === 1 ? "#000000" : "#ffffff"
        MouseArea { anchors.fill: parent }
    }

    ListModel { id: historyModel }
}
