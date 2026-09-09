// Package device identifies which reMarkable the backend is running on. Panel
// geometry, colour capability and the presence of a front light differ between
// the Paper Pro and the reMarkable 1 and 2, so the rest of the backend asks
// here instead of assuming the hardware the project was developed on.
package device

import (
	"os"
	"strings"

	"tesserae-remarkable/backend/internal/config"
)

// FallbackKind is the stock Tesserae device kind used when the server does
// not have this tablet's catalog entry installed. It shares the protocol of
// the reMarkable entries, so the server moves a device to the right kind on
// its own once the entry appears.
const FallbackKind = "esp32_client"

// Profile describes one supported panel. It is reported to the frontend and
// included in diagnostics, so every field is safe to show the user.
type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Machine    string `json:"machine,omitempty"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Color      bool   `json:"color"`
	Frontlight bool   `json:"frontlight"`
	Buttons    bool   `json:"buttons"`
	Known      bool   `json:"known"`
	// Kind is the Tesserae hardware-catalog id for this tablet and Gamut the
	// panel colour space it declares when pairing.
	Kind  string `json:"kind"`
	Gamut string `json:"gamut"`
}

var (
	PaperPro = Profile{ID: "rmpp", Name: "reMarkable Paper Pro", Width: 1620, Height: 2160, Color: true, Frontlight: true, Known: true, Kind: "remarkable_paper_pro", Gamut: "rgb24"}
	RM2      = Profile{ID: "rm2", Name: "reMarkable 2", Width: 1404, Height: 1872, Known: true, Kind: "remarkable_2", Gamut: "gray_16"}
	RM1      = Profile{ID: "rm1", Name: "reMarkable 1", Width: 1404, Height: 1872, Known: true, Buttons: true, Kind: "remarkable_1", Gamut: "gray_16"}
)

// machineSources are read in order. Both files carry the same string on every
// firmware this project supports; the second is the fallback for a kernel that
// does not register a SoC device.
var machineSources = []string{"/sys/devices/soc0/machine", "/proc/device-tree/model"}

// Detect reads the machine name from the running system. An unrecognised
// tablet still yields a usable profile: the installer is what refuses unknown
// hardware, and the backend only needs sensible display defaults.
func Detect() Profile { return DetectIn(machineSources) }

func DetectIn(sources []string) Profile {
	for _, path := range sources {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		// The device tree node is NUL-terminated.
		machine := strings.TrimSpace(strings.TrimRight(string(b), "\x00\n"))
		if machine == "" {
			continue
		}
		return Identify(machine)
	}
	return Identify("")
}

// Identify maps a machine name onto a profile. The reMarkable 1 reports two
// different names depending on production batch, and both are in the wild.
func Identify(machine string) Profile {
	machine = strings.TrimSpace(machine)
	var p Profile
	switch machine {
	case "reMarkable Ferrari":
		p = PaperPro
	case "reMarkable 2.0":
		p = RM2
	case "reMarkable 1.0", "reMarkable Prototype 1":
		p = RM1
	default:
		// Fall back to the greyscale geometry shared by every reMarkable that
		// is not a Paper Pro rather than inventing a resolution.
		p = Profile{ID: "unknown", Name: displayName(machine), Width: 1404, Height: 1872, Kind: "remarkable_2", Gamut: "gray_16"}
	}
	p.Machine = machine
	return p
}

func displayName(machine string) string {
	if machine == "" {
		return "unknown reMarkable"
	}
	return machine
}

// greyRamp is the 16-level ramp the reMarkable 1 and 2 panels render. Dithering
// a colour dashboard onto it also performs the colour-to-grey conversion, which
// is why these devices benefit from the same setting the Paper Pro uses for
// banding.
var greyRamp = []string{
	"#000000", "#111111", "#222222", "#333333", "#444444", "#555555", "#666666", "#777777",
	"#888888", "#999999", "#aaaaaa", "#bbbbbb", "#cccccc", "#dddddd", "#eeeeee", "#ffffff",
}

// Palette returns the colours this panel can show, used as the dither target
// when the user has not configured one.
func (p Profile) Palette() []string {
	if p.Color {
		return config.DefaultDitherPalette
	}
	return greyRamp
}

// DefaultDeviceID derives a Tesserae device id from the tablet model and the
// tail of its MAC address, e.g. "remarkable2-d5954c".
func (p Profile) DefaultDeviceID(mac string) string {
	tail := strings.ToLower(strings.ReplaceAll(mac, ":", ""))
	if len(tail) > 6 {
		tail = tail[len(tail)-6:]
	}
	prefix := map[string]string{"rmpp": "paperpro", "rm2": "remarkable2", "rm1": "remarkable1"}[p.ID]
	if prefix == "" {
		prefix = "remarkable"
	}
	if tail == "" {
		return prefix
	}
	return prefix + "-" + tail
}
