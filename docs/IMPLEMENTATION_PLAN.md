> Historical: the plan this app was built from, written before any code. The README is the current reference. The `reference-software/` folder it mentions was a local copy of trmnl-remarkable and is not part of this repository.

# Tesserae for reMarkable: findings and implementation plan

Status: **proposal for approval, no code written yet.**
Date: 2026-09-09

This document records what was learned from the Tesserae documentation and
server source, from the MIT-licensed `trmnl-remarkable` reference app, and
from reMarkable's own hardware, and then proposes how to build a Tesserae
client for the reMarkable as an AppLoad app derived from that reference.

---

## 1. What a Tesserae client is

Tesserae (https://docs.tesserae.ink) is a self-hosted dashboard server. It
composes a dashboard in headless Chromium at the exact pixel size of a panel,
converts the result into the bytes that panel wants (a *renderer*), and hands
the frame to a thin *client* on the device. The client does not lay anything
out; it fetches, paints and sleeps.

Two device-facing transports exist. MQTT is the legacy path. **REST (v1,
`/api/v1/device/...`) is the default since v0.52 and the only path new work
should use.** Separately, Tesserae also emulates the TRMNL BYOS endpoints
(`/api/setup`, `/api/display`, `/api/log`) so stock TRMNL firmware and the
KOReader plugin work unchanged. That is the protocol the reference app speaks
today.

### 1.1 Why the native REST API, not TRMNL BYOS emulation

The quickest port would be to keep the reference app's TRMNL client and point
it at Tesserae's `/api/display`. That is a poor fit for this tablet:

| Concern | TRMNL BYOS path | Native REST v1 path |
|---|---|---|
| Image format | `trmnl_png` is **1-bit black/white only** (or `trmnl_png_color`, an indexed Spectra-6 palette). Throws away the reMarkable's 16 greys and the Paper Pro's colour. | Any renderer: full-colour PNG, or a 4-bpp **16-level greyscale** buffer dithered server-side. |
| Pairing | 5-char token typed by hand, or MAC auto-provision. | Zero-touch discover + one admin click, 6-digit pairing code fallback, MAC auto-claim after a wipe. |
| Sleep timing | `refresh_rate` only. | `next_poll_s` (server resolves schedules, rotations, quiet hours, widget-declared change times), optional `wake_at` for wall-clock aligned wakes, `sleep_until` reporting for smart sync. |
| Config | Embedded in `/api/display`. | Full per-kind config block on every `/status`: `sleep_interval_s`, `always_on`, `awake_poll_s`, more. |
| Telemetry | Headers only. | JSON heartbeat: battery %, mV, RSSI, IP, MAC, model, firmware. `/log` for remote diagnostics. |
| Future features | None. | Buttons, touch strokes, quiet-hours sleep-through, synchronized wake, patches. |

Decision: implement the **native REST v1 client**. The hardware JSON in
section 5 registers the tablets as first-class Tesserae hardware SKUs.

### 1.2 The REST v1 contract the client must implement

Verified against `docs/dev/client-protocol` and `app/rest_api.py` on `main`.

**Pairing**

- `POST /api/v1/device/discover` (no auth). Body: `device_id`, `kind`,
  `mac` (required, real MAC, no placeholders), `panel_w`, `panel_h`,
  `rotation`, `gamut`, `name`, `fw_version`. `device_id` must match
  `^[a-z][a-z0-9_-]{1,31}$`. Response while unregistered:
  `{registered:false, retry_after_s:30}`; poll again on that cadence. After
  the admin clicks Register (or if the MAC is already known) the response
  carries `device_token`, `device_id` (adopt it, it may differ from the one
  announced; `X-Tesserae-Device-Id-Changed` header says so) and `config`.
- `POST /api/v1/device/register` with header `X-Pairing-Code: <6 digits>`
  and the same body. Returns the token immediately; idempotent for an
  existing `device_id` (`reused_existing:true`). Code has a 15-minute TTL.
- Both endpoints are rate-limited (10 failed attempts / 60 s / IP, 429 with
  `Retry-After`).
- `kind` must resolve in the server's device registry. Hardware-catalog
  entries register there under their `id`, so `kind: "remarkable_paper_pro"`
  is valid once the JSON in section 5 ships. A re-declared kind on a later
  discover/register moves an already-paired instance to the SKU
  (`_maybe_heal_kind`, same-protocol siblings only).

**Steady state (one wake)**

1. `POST /api/v1/device/<id>/status` with `Authorization: Bearer <token>`.
   Body: `battery_pct`, `battery_mv`, `rssi`, `ip`, `mac`, `model`,
   `fw_version`, `panel_w/h`, `sleep_until` or `next_sleep_s`,
   `can_stay_awake`. Response: `config`, `next_poll_s`, optional `wake_at`,
   `server_time`, `local_time`, `tz`, `rotation` block.
2. `GET /api/v1/device/<id>/frame` with `If-None-Match: "<last render_id>"`.
   `200` gives `{url, format, panel_w, panel_h, native_w, native_h,
   render_id, renderer_id, rotate?, scale?, bg?, saturation?}` plus `ETag`
   and `Content-Location`. `304` = unchanged. `204` = no dashboard bound yet.
3. `GET <url>` (`/renders/<render_id>.<format>`, no auth on LAN, or a signed
   URL when the server has public-network mode on). Paint it.
4. Sleep `next_poll_s` seconds (or until `wake_at`).

`next_poll_s` is the configured `sleep_interval_s` **capped** by the next
projected content change. It is never longer than the interval. The server
does all schedule, quiet-hours and timezone work; the client must not.

**Optional**: `POST /api/v1/device/<id>/log` `{level, msg}`.

### 1.3 Hardware catalog

`hardware/<vendor>/<model>.json` is a data-only SKU definition validated by
`schema/hardware.schema.json`. It names a `protocol` (a `devices/<id>/`
folder) whose Python module and config form it inherits, and may override
`renderers`, `panel`, `refresh_floor_s`, `touch`, etc. The bundled
`hardware/seeed/reterminal_e1003.json` (protocol `esp32_client`, renderer
`esp32_gray_bin`, 1872x1404, `gray_16`) is the closest existing entry to a
reMarkable 2 and is the shape to mirror.

---

## 2. The reference app (`trmnl-remarkable`)

Layout: a Go backend (`backend/cmd/trmnl-remarkable`, static, ARM64 for the
Paper Pro and ARMv7 for rM1/rM2) talks to a QML frontend
(`app/ui/TRMNL.qml`) over AppLoad's two-packet `SOCK_SEQPACKET` protocol
(`backend/internal/protocol`). The QML runs inside xochitl via XOVI +
AppLoad, so the app never touches the framebuffer directly: it sets a QML
`Image.source` and the reMarkable display stack paints it.

What to **keep as-is** (rename only):

- Build system: PowerShell scripts, Go cross-builds, `rcc` resource bundle,
  `qmllint`, bundle self-check, GitHub Actions CI incl. the Python AppLoad
  harness that drives the backend against a mock server.
- AppLoad `protocol` package, `device` detection (`/sys/devices/soc0/machine`
  → Paper Pro / rM2 / rM1 profile with width, height, colour, front light),
  `brightness` (front light + watchdog script), `power/rtc.go` (RTC
  wakealarm), `cache` (atomic image cache with index), `dither`
  (Floyd-Steinberg to a panel palette), `batterytest`, `update` (GitHub
  release check, off by default), `config` load/save (0600, atomic).
- Settings-screen structure, controls panel, history, diagnostics, brightness
  schedule, battery-life test, keyboard handling, e-ink cleanup refresh.
- Device scripts: `install.sh` (model/firmware gate, staged install,
  backups, XOVI start), `uninstall.sh`, `recover-stock.sh`,
  `diagnostics.sh`; the localhost web installer over SSH.
- Security posture: owner-only config, secrets redacted from diagnostics and
  logs, redirect and image-size checks, no telemetry.

What must **change**:

- `backend/internal/trmnl` → a new `tesserae` client package (section 3).
- `fetch()`/`scheduler()` in `main.go`: TRMNL `refresh_rate` → Tesserae
  `next_poll_s`/`wake_at`; add heartbeat, ETag handling, 204 handling,
  pairing state machine, `.bin` decoding.
- Config: `api_key`/`device_id` → server URL, device token, device id, kind,
  pairing state; new power-mode settings.
- Transport policy: the reference requires HTTPS except loopback. Tesserae
  is plain HTTP on the LAN by design, so allow `http://` to private/LAN
  hosts and require HTTPS for public hosts (with an explicit override).
- Power: the reference only arms the RTC alarm and relies on xochitl's own
  auto-sleep. The brief asks for active deep sleep with overrides
  (section 4).
- Installer: Windows-only today (`-H=windowsgui`, winres, `openBrowser`).
  Carl's machine is macOS, so build it for macOS too.

---

## 3. reMarkable screen and rendering facts that shape the design

| | reMarkable 1 | reMarkable 2 | reMarkable Paper Pro |
|---|---|---|---|
| Machine string | `reMarkable 1.0` / `reMarkable Prototype 1` | `reMarkable 2.0` | `reMarkable Ferrari` |
| Panel | 10.3" E Ink Carta | 10.3" E Ink Carta (reMarkable: "partially powered by E Ink Carta") | 11.8" "Canvas Color" (E Ink Gallery 3 class colour e-paper) |
| Native pixels | 1872 x 1404 landscape; mounted portrait **1404 x 1872** | same, **1404 x 1872** portrait | 2160 x 1620 landscape; mounted portrait **1620 x 2160** |
| Density | 226 ppi | 226 ppi | 229 ppi |
| Tones | 16 grey levels (4 bpp) | 16 grey levels | Colour. Gallery 3 uses CMYW particles and reproduces a muted, limited colour set plus greys; the reference app dithers to a 6-colour palette (black, white, red, yellow, blue, green) because that is what reads well on it. App framebuffer is RGBA 1620 x 2160 (6528-byte stride). |
| Front light | no | no | yes (`/sys/class/backlight/rm_frontlight`, 0..2047) |
| Buttons | 3 physical (left, home, right) | none | none |
| Touch | yes (capacitive) | yes | yes |
| CPU / arch | i.MX6 SoloLite, ARMv7 | i.MX7D 1.2 GHz dual, 1 GB, ARMv7 | i.MX8M family ("imx8mm-ferrari"), aarch64 |
| Battery | 3000 mAh | 3000 mAh | larger than rM2 (reMarkable does not publish mAh) |
| Firmware window (installer) | 3.20.x to 3.27.x | 3.26.x, 3.27.x | 3.26.x, 3.27.x |

Consequences:

1. **The app does not drive the panel.** Qt inside xochitl paints the image
   and the reMarkable's EPDC/waveform layer quantises it. We cannot pick a
   waveform or bit depth; we can only supply pixels at the right size and ask
   AppLoad for a full-panel cleanup refresh. So "rendering" on the client is:
   decode → optional colour transform → QML `Image` with fit/fill/stretch
   and orientation → cleanup flash.
2. **Serve frames at native size.** Composition at exactly 1404x1872 or
   1620x2160 avoids scaling blur on text. The hardware JSON declares the
   portrait mount as both logical and native dimensions so no client-side
   rotation is needed (the panel's Rotation control on the server still
   works if someone mounts it landscape).
3. **Greyscale tablets want 16-level frames dithered on the server.** The
   reference project found colour dashboards arrive "flat" on rM1/rM2 because
   the driver quantises without diffusion, and added on-device
   Floyd-Steinberg as a workaround. Tesserae already has the right renderer:
   `esp32_gray_bin` emits a raw 4-bpp 16-grey buffer, dithered with the
   algorithm chosen on the device card (Floyd-Steinberg, Atkinson, Jarvis,
   Stucki, Bayer, halftone, none) plus a contrast slider. A 1404x1872 frame
   is exactly 1,314,144 bytes; the client unpacks nibbles (high nibble =
   left pixel, 0x0 black, 0xF white) into an 8-bit grey PNG for QML. This is
   the same glass class as the Seeed reTerminal E1003, which Tesserae already
   drives this way on real hardware.
4. **The Paper Pro wants a full-colour PNG** and should let the reMarkable
   colour pipeline do the quantisation, which the reference validated as
   "full-color display" of a 1620x2160 PNG. Tesserae's accepted `gamut`
   values include `rgb24` ("full 24-bit colour passthrough"): with the
   `circuitpython_png` renderer this yields an un-quantised RGB PNG in
   composition orientation. Fallback if that pairing misbehaves:
   `pi_png` (RGB PNG rotated to landscape with a `rotate` hint the client
   applies). Keep the reference's optional on-device dither to the 6-colour
   Paper Pro palette as a user toggle ("Smooth gradients").
5. **Refresh cost.** A full colour repaint on the Paper Pro takes on the
   order of a second and flashes; greyscale is faster. Neither matters for a
   dashboard, but it argues for honouring `304 Not Modified` strictly (no
   repaint when the digest is unchanged) and for a `refresh_floor_s` of 60.
6. **Out of scope hardware.** Paper Pro Move (7.3", 954 x 1696) and anything
   the reference installer refuses. Listed as future work only.

---

## 4. Power and deep sleep design

What is known from the reference project's hardware validation:

- `/sys/class/rtc/rtc0/wakealarm` is writable and wakes the Paper Pro from
  deep suspend; the journal shows an RTC wake, the refresh, and a return to
  deep suspend about five seconds later. Same PIDs survive suspend, so the
  backend and AppLoad app persist across sleep cycles.
- The reference does **not** initiate suspend itself; it depends on the
  user enabling reMarkable's Auto-sleep and disabling Auto power-off. On
  the validated setup the dashboard stayed visible during sleep.
- Idle backend cost is negligible (about 9.7 MiB RSS, zero CPU ticks over
  30 s); the battery cost is wakes, Wi-Fi and the front light.

Proposed behaviour, all selectable in Settings:

**Power mode** (three-way):

1. **Deep sleep between refreshes** (default when on battery). After a
   successful cycle the backend (a) reports `sleep_until` in the heartbeat,
   (b) arms the RTC alarm at `wake_at` if present else `now + next_poll_s`,
   minus a configurable *wake lead* (default ~8 s) covering resume plus Wi-Fi
   re-association, then (c) after a *grace period* (default 20 s, cancelled by
   any touch or open overlay) requests system suspend via
   `systemctl suspend` (logind). If suspend is refused or unavailable, fall
   back to the reference behaviour: alarm only, rely on the tablet's
   auto-sleep, and say so in Diagnostics.
2. **Always on**. Never suspend, clear the alarm, advertise
   `can_stay_awake: true`, and poll on the server's `awake_poll_s` /
   `next_poll_s` (server may then hand back short intervals; most polls
   answer 304 with no repaint).
3. **Always on while charging, deep sleep on battery** (recommended default).
   Reads `/sys/class/power_supply/*/status`; `can_stay_awake` is advertised
   only while charging so the server's `always_on` option appears only when
   it is honest. On unplug the next cycle re-arms the alarm and suspends.

Also:

- Honour a server `config.always_on: true` as a request to stay awake, but a
  local "Deep sleep" choice wins (the device knows its own power state; the
  protocol says advertise only what the supply can sustain).
- Keep the reference's **minimum interval floor** and **battery saver**
  (stretch interval below N% on battery) as client-side safety, since only
  the client knows the battery. Report the stretched `sleep_until` so smart
  sync stays accurate.
- **Drop client-side quiet hours** in favour of Tesserae's per-device quiet
  hours with "sleep through quiet hours", which the server resolves into
  `next_poll_s`. (Cheap to keep as a hidden legacy option if you prefer.)
- On resume from any cause (`Qt.ApplicationActive` or RTC), wait for
  connectivity (bounded retries), then run a cycle immediately.
- Never suspend while a settings overlay or the keyboard is open, during a
  battery test's first sample, or within the grace period after a touch.
- Front light: keep the reference's system/schedule/manual modes; turn it
  off before suspend if the schedule says so (the panel needs no light to
  hold an image).

Items that only hardware can answer are listed in section 8 as a phase-0
spike.

---

## 5. Hardware JSON for Tesserae (`hardware/remarkable/*.json`)

Three files, one per model, protocol `esp32_client` (the maintainer's
primary REST protocol; its config form carries `sleep_interval_s`,
`always_on`, `awake_poll_s`). Draft content, to be validated against
`schema/hardware.schema.json` and `tests/test_hardware_catalog.py` on a dev
server before the PR.

`hardware/remarkable/paper_pro.json`
```json
{
  "tesserae_compat": "1.x",
  "id": "remarkable_paper_pro",
  "name": "reMarkable Paper Pro",
  "vendor": "reMarkable",
  "url": "https://remarkable.com/products/remarkable-paper/pro",
  "icon": "device-tablet",
  "description": "11.8 inch Canvas Color e-paper tablet (E Ink Gallery 3 class), 1620x2160 portrait, 229 ppi, with front light. Runs the tesserae-remarkable AppLoad app, which speaks the v1 REST device API and paints a full-colour PNG through the tablet's own colour pipeline.",
  "protocol": "esp32_client",
  "renderers": ["circuitpython_png"],
  "panel": {
    "w": 1620,
    "h": 2160,
    "orientation": "portrait",
    "name": "11.8 inch Canvas Color (1620x2160)",
    "gamut": "rgb24",
    "native_w": 1620,
    "native_h": 2160
  },
  "refresh_floor_s": 60,
  "image_format": "png",
  "notes_md": "Requires Developer Mode, XOVI and AppLoad. The panel reproduces a limited colour set, so keep dashboards to strong, flat colours. The client optionally dithers to a six-colour palette on the device. Pairs by zero-touch discover (Wi-Fi MAC) or a 6-digit code entered in the app's Settings."
}
```

`hardware/remarkable/remarkable_2.json`
```json
{
  "tesserae_compat": "1.x",
  "id": "remarkable_2",
  "name": "reMarkable 2",
  "vendor": "reMarkable",
  "url": "https://remarkable.com/products/remarkable-2",
  "icon": "device-tablet",
  "description": "10.3 inch monochrome E Ink Carta tablet, 1404x1872 portrait, 226 ppi, 16-level greyscale. Runs the tesserae-remarkable AppLoad app over the v1 REST device API and takes the 4-bpp 16-grey buffer from esp32_gray_bin, dithered server-side.",
  "protocol": "esp32_client",
  "renderers": ["esp32_gray_bin"],
  "panel": {
    "w": 1404,
    "h": 1872,
    "orientation": "portrait",
    "name": "10.3 inch monochrome E Ink (1404x1872, 16 greys)",
    "gamut": "gray_16",
    "native_w": 1404,
    "native_h": 1872
  },
  "refresh_floor_s": 60,
  "image_format": "bin",
  "notes_md": "Wire format is 1314144 bytes (1404*1872/2), row-major, high nibble = left pixel, 0x0 black to 0xF white; the client unpacks it to an 8-bit grey image. Pick the dither on the device card; Floyd-Steinberg suits photos, none suits flat UI."
}
```

`hardware/remarkable/remarkable_1.json`: identical to the rM2 entry with
`id: remarkable_1`, `name: reMarkable 1`, the rM1 product URL, and a note
about its three physical buttons (phase-4 button support).

Also in the PR: a row per SKU in `docs/compatibility.md` and, once
validated, the tested-hardware table.

Fallback when a server predates these entries: the app pairs as
`circuitpython_generic` with `gamut: rgb24`, `format: png`, explicit
`panel_w/h`, and dithers on the device. The UI explains that updating
Tesserae (or dropping the JSON files into `hardware/`) unlocks the native
path.

---

## 6. Application design

### 6.1 Naming and layout

- Repo root becomes the app; the reference stays under `reference-software/`
  for attribution (MIT notice retained in `THIRD_PARTY_NOTICES.md`).
- Go module `tesserae-remarkable`; AppLoad id `tesserae.remarkable`, name
  "Tesserae"; QML `app/ui/Tesserae.qml`; backend `backend/cmd/tesserae-remarkable`;
  mock server `backend/cmd/tesserae-mock`; on-device paths
  `~/.config/tesserae-remarkable`, `~/.cache/tesserae-remarkable`,
  `~/.local/share/tesserae-remarkable`; bundle dir
  `/home/root/xovi/exthome/appload/tesserae-remarkable`.
- New packages: `internal/tesserae` (REST client, pairing, envelopes),
  `internal/frame` (PNG validation, 4-bpp grey unpack, transforms),
  `internal/power` grows suspend control next to `rtc.go`.
- `hardware/remarkable/*.json` kept in this repo too, so the app can show the
  exact files a user needs to add to an older server.

### 6.2 Backend state machine

`unconfigured → pairing (discover loop | code) → paired → running`, with
`running` cycling `heartbeat → frame → paint → schedule sleep`. Persisted:
server URL, device id, device token (0600, redacted), kind, last
`render_id`/ETag, last frame path, last `config` block, last `next_poll_s`,
`wake_at`.

Cycle details:

- Heartbeat first (config and clock before paint, per the spec).
- `frame`: `200` → download to the cache atomically with size and header
  checks, decode by `format`; `304` → keep the current image, still record
  a successful cycle; `204` → show "Bind a dashboard to this device in
  Tesserae"; `401/403` → mark token invalid and return to pairing;
  `429`/network errors → exponential backoff bounded by `Retry-After`.
- Errors are also posted to `/log` (toggle, default on) so they appear in
  Settings → Events.
- Manual controls: Refresh now (drops the ETag so the server answers 200),
  Re-pair, Forget device, Clear cache, Test connection (does a `status`
  round trip and shows `next_poll_s`, local time and config).

### 6.3 Frame handling

- `png`: validate header (PNG/JPEG/BMP, dimension caps), cache, apply
  optional invert and optional 6-colour or 16-grey dither, display with
  fit/fill/stretch and auto/portrait/landscape orientation. Apply the
  envelope's `rotate` quarter-turns if the renderer sends them.
- `bin`: require `len == native_w*native_h/2` for the declared geometry,
  unpack to an 8-bit grey image, encode PNG into the cache. Reject anything
  else with a clear diagnostic (wrong renderer or panel on the server).
- Full-panel cleanup refresh after each new frame, as the reference does.

### 6.4 Settings screen

Same structure as the reference (full-screen overlay, Flickable column,
Save/Test/Reset row, keyboard dismiss), with these sections:

1. **Server and pairing**: server URL (http on LAN allowed), device id
   (prefilled `remarkable-<last 6 of MAC>`), display name, pairing status
   line, "Pair with 6-digit code" field, Re-pair / Forget device.
2. **Display**: fit, orientation, invert, smooth gradients (on-device
   dither), and a read-only line showing the server's renderer and frame
   geometry from the last envelope.
3. **Power**: power mode (3-way), grace seconds, wake lead, minimum interval
   floor, battery saver, and a read-only "Server schedule" line
   (`sleep_interval_s`, `always_on`, next poll time, `wake_at`).
4. **Front light** (Paper Pro only): as the reference.
5. **Battery life test**, **History**, **Diagnostics**: as the reference,
   plus pairing state and last heartbeat response.
6. **Logging**: level, forward errors to Tesserae, update check (off).

### 6.5 Installer and build

- Keep `scripts/build.ps1` / `build-release.ps1` (they run under `pwsh` on
  macOS) and add a `Makefile` with the same steps for people without
  PowerShell.
- Make the localhost installer cross-platform: guard the Windows-only bits
  (`-H=windowsgui`, winres, browser launch) behind build tags and produce a
  macOS build first, Windows second. Add a developer `scripts/deploy.sh`
  that scps the bundle and runs `device/install.sh` over SSH.
- CI: existing Linux job (tests, vet, shellcheck, qmllint, both device
  builds, AppLoad harness against the new Tesserae mock, govulncheck) plus a
  macOS installer build.

### 6.6 Tesserae mock server

Rewrite `trmnl-mock` as `tesserae-mock`: `/api/v1/device/discover`
(unregistered until a flag flips, then MAC-claim), `/register` with a fixed
code, `/status` (config, `next_poll_s`, `wake_at`), `/frame` with ETag/304/204
modes, `/renders/*` serving generated PNG and 4-bpp grey `.bin` frames, and
`/log`. The Python AppLoad harness drives the full pair → paint → 304 flow.

---

## 7. Work plan

**Phase 0: spikes (before writing the app, roughly 1 to 2 days)**

1. On the tablet: confirm `systemctl suspend` works from a backend process,
   RTC wake fires and the app resumes; observe what is on screen during
   suspend (does xochitl draw its sleep screen over the dashboard?); time
   Wi-Fi re-association after wake; sample current in each power mode.
2. On a local Tesserae dev server (Docker): drop the three hardware JSON
   files in, run `tests/test_hardware_catalog.py`, pair a curl-driven fake
   client as `remarkable_2` and `remarkable_paper_pro`, and confirm the
   frames come back as a 1,314,144-byte `.bin` and an RGB PNG at 1620x2160
   (`circuitpython_png` + `rgb24`; fall back to `pi_png` if not).
3. Confirm where the server ingests `can_stay_awake` and whether
   `always_on` appears in the config block for `esp32_client` SKUs without
   further schema additions.

**Phase 1: port and protocol (core deliverable)**

4. Copy the reference into place, rename everything, strip TRMNL-specific
   code, and get the renamed app building, installing and launching.
5. `internal/tesserae` client with unit tests: discover/register/status/frame
   /log, auth headers, ETag, 204, 429, LAN-http transport policy.
6. Pairing state machine and UI; config migration; `tesserae-mock` and the
   harness test.
7. Cycle scheduler driven by `next_poll_s`/`wake_at`; heartbeat with
   battery, RSSI, IP, MAC, model, firmware; PNG path on the Paper Pro.

**Phase 2: greyscale and power**

8. 4-bpp grey decoder and the rM1/rM2 path; on-device dither toggle.
9. Power modes, active suspend with grace and cancel rules, wake lead,
   `sleep_until` reporting, charging detection, fallback to alarm-only.
10. Battery test and diagnostics updated for the new cycle model.

**Phase 3: publish**

11. Hardware JSON PR to `dmellok/tesserae` with compatibility-matrix rows and
    real-hardware evidence from phase 2.
12. macOS installer build, docs (README, install, privacy, compatibility,
    validation record), first tagged release with SHA256SUMS.

**Phase 4 (optional, after approval of the above)**

13. Touch forwarding: taps and swipes on the dashboard sent as
    `touch_x0..` on `/frame` (set `touch: true` in the hardware JSON).
14. reMarkable 1 physical buttons → `button=left|refresh|right`.
15. Local frame cache for decks / collections (the tablet has plenty of
    storage).

---

## 8. Open questions for you

1. Which tablet(s) do you own for testing? The reference was only validated
   on a Paper Pro; rM1/rM2 support is untested upstream.
2. Do you run Tesserae already (version, URL, HTTP or behind HTTPS)? Can I
   run a local Docker dev server for the phase-0 checks?
3. Default power mode: "always on while charging, deep sleep on battery" as
   proposed, or plain deep sleep?
4. Drop client-side quiet hours in favour of the server's, as proposed?
5. Installer priority: macOS first (your machine), Windows kept via CI?
6. Repository/GitHub naming for the app and for the Tesserae PR
   (`hardware/remarkable/…`, vendor "reMarkable").
7. Keep the brightness schedule and battery-life test features from the
   reference? (Proposal: yes, they are independent of the protocol.)

---

## 9. Sources consulted

- https://docs.tesserae.ink (home, client protocol spec, add hardware
  support, set up a device, install a client, REST transport, screens and
  compatibility, OTA contract, frame-cache, protocol v2 touch, touch
  interactions, physical buttons, OpenAPI, architecture, Kindle quickstart).
- `dmellok/tesserae` on GitHub: `schema/hardware.schema.json`,
  `app/hardware_catalog.py`, `app/rest_api.py` (discover/register/format/
  kind healing), `app/quantizer.py` (gamut list incl. `gray_16`, `rgb24`),
  `devices/{trmnl_client,esp32_client,pi_png_client,circuitpython_generic,
  crosspoint_gray}`, `renderers/{trmnl_png,trmnl_png_color,pi_png,
  esp32_gray_bin}`, `hardware/{trmnl/x.json,seeed/reterminal_e1003.json}`.
- `reference-software/trmnl-remarkable`: README, docs (compatibility,
  install, privacy, maintenance, validation baseline and v1.0 to v2.4),
  CHANGELOG, `backend/` packages, `app/ui/TRMNL.qml`, device scripts,
  build scripts, CI, installer outline.
- remarkable.com product pages for the reMarkable 2 and Paper Pro.
