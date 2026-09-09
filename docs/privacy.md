# Privacy and data handling

Tesserae for reMarkable has no telemetry or analytics. It talks only to the
Tesserae server you configure, plus GitHub's release API if you turn on the
optional update check.

## Data stored on the tablet

- Configuration and the device token: `/home/root/.config/tesserae-remarkable/config.json` (owner-only, mode 0600)
- Downloaded frames: `/home/root/.cache/tesserae-remarkable/`
- Refresh history, runtime state, logs and the battery test: `/home/root/.local/share/tesserae-remarkable/`
- The app itself: `/home/root/xovi/exthome/appload/tesserae-remarkable/`

The token is never returned to the QML frontend and is redacted from
diagnostics. Frame URLs may carry a signature; they are stripped from error
messages before they reach the screen, the history or the log.

## Network data

Every heartbeat to your server carries the Wi-Fi MAC address, model name, app
version, panel size, battery percentage and voltage, charger state, Wi-Fi signal
strength and IP address. Errors are forwarded to the server's Events page when
"Report errors to Tesserae" is on (default). The device token is sent as a
bearer header on every authenticated request.

Plain HTTP is used only for servers on your local network (private, loopback or
link-local addresses and local-only names) unless you explicitly allow it for
any host. HTTPS is always accepted. Redirects to another origin are refused.

## Update check

Off by default. When on, the tablet asks `api.github.com` once a day for the
newest release tag, which reveals the tablet's IP address to GitHub. Nothing
else is sent.

## Removal

Deleting the app directory removes the app. Deleting the three data
directories above removes settings, the token, cache, history and logs. Delete
the device in Tesserae's Settings → Devices to revoke the token server-side.
