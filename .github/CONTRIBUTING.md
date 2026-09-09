# Contributing

Issues and pull requests are welcome. Please read the README first, and never
paste a device token, SSH password or unredacted diagnostics into an issue.

## Before you open a pull request

```
make test          # gofmt, go vet, go test, qmllint
make build         # both device bundles
```

The AppLoad socket harness (`make integration`) needs Linux; CI runs it.

Keep the tablet-facing behaviour conservative: the app must never leave a
tablet asleep without a wake alarm, never touch anything outside `/home/root`,
and never send the device token anywhere but the configured server.

## Testing on hardware

Say which tablet and reMarkable OS version you tested on, and against which
Tesserae version. `Diagnostics` in the app and `device/diagnostics.sh` print
the model and firmware.
