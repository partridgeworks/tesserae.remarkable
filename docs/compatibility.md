# Compatibility

| Component | Status |
|---|---|
| reMarkable 2 (`reMarkable 2.0`, armv7l) on OS 3.27.3 | Supported; developed and tested on this device |
| reMarkable 1 (`reMarkable 1.0` or `reMarkable Prototype 1`, armv7l) | Builds and installs through the same runtime; not yet tested on hardware |
| reMarkable Paper Pro (`reMarkable Ferrari`, aarch64) | Builds; the colour PNG path is untested on hardware |
| Paper Pro Move and any other model | Not supported (the install script refuses them) |
| reMarkable OS 3.26.x and 3.27.x (3.20.x to 3.27.x on the rM1) | Accepted by `device/install.sh`; the window comes from the AppLoad runtime this app relies on |
| XOVI 0.3.3, AppLoad 0.5.3 | The runtime versions this was developed against |
| Tesserae 0.392.0 | Server version used for development; the v1 REST device API is additive within v1 |

## Panels

| Device | Resolution | Tones | Front light | Tesserae kind | Renderer |
|---|---|---|---|---|---|
| reMarkable 2 | 1404 x 1872 | 16 greys | No | `remarkable_2` | `esp32_gray_bin` (4-bpp, server-dithered) |
| reMarkable 1 | 1404 x 1872 | 16 greys | No | `remarkable_1` | `esp32_gray_bin` |
| Paper Pro | 1620 x 2160 | Colour | Yes | `remarkable_paper_pro` | `circuitpython_png` with the `rgb24` gamut (plain PNG) |

The app reads `/sys/devices/soc0/machine` to decide, falling back to
`/proc/device-tree/model`. Without the catalog entry on the server the app
pairs as `esp32_client` and converts its Spectra-6 buffer to grey until the
entry appears.

Do not bypass the model or firmware checks in `device/install.sh`. reMarkable
updates can change private APIs, framebuffer behaviour, runtime compatibility
or SSH access. Before updating the tablet, check the AppLoad project for the
new firmware's status and keep a recovery path available.
