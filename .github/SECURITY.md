# Security

Report vulnerabilities privately through GitHub's private vulnerability
reporting for this repository rather than a public issue. Do not include a
device token, SSH password or private key in a report.

What the app does to limit exposure:

- The device token lives only in an owner-only (0600) file on the tablet, is
  never returned to the frontend, and is redacted from diagnostics and logs.
- Requests go only to the configured Tesserae server (and, if enabled, the
  GitHub release API for the update check). Cross-origin redirects are refused.
- Plain HTTP is accepted only for servers on the local network unless the
  owner explicitly allows any host.
- Downloaded frames are size- and dimension-checked before decoding.
- The app writes only under `/home/root` and never changes system partitions or
  the tablet's global power settings; it does request suspend through the same
  `systemctl suspend` path the tablet's own interface uses.
