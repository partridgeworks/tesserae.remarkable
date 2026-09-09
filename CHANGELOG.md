# Changelog

## 0.1.0 (unreleased)

First release of Tesserae for reMarkable, derived from TRMNL for reMarkable.

- Speaks the Tesserae v1 REST device API: zero-touch discovery with one-click
  Register, 6-digit pairing code fallback, MAC auto-claim, ETag-conditional
  frame polls, heartbeat with battery, RSSI, IP and MAC, server-driven
  `next_poll_s` and `wake_at`, log forwarding.
- Paints full-colour PNG frames and the server-dithered 16-grey `.bin`
  frames (also 2-bpp, 1-bpp and Spectra 6 layouts) through the tablet's own
  display stack.
- Deep sleep between refreshes with an RTC wake alarm and active suspend;
  power modes for battery, mains and "awake while charging for up to N hours".
- Hardware catalog entries for the reMarkable 2, reMarkable 1 and Paper Pro,
  with automatic fallback to the stock `esp32_client` kind until they are
  installed on the server.
- Plain HTTP is accepted for servers on the local network.
