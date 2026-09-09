package power

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// systemctl is what xochitl itself uses to enter deep suspend on this
// firmware, so going through it keeps the tablet's own resume path intact.
const systemctl = "/usr/bin/systemctl"

// SuspendAvailable reports whether the tablet can be told to sleep.
func SuspendAvailable() bool {
	st, err := os.Stat(systemctl)
	return err == nil && st.Mode()&0111 != 0
}

// Suspend asks systemd to put the tablet into deep suspend. It returns once
// the request has been accepted; the process is frozen until the RTC alarm
// or a power-button press wakes the tablet.
func Suspend(ctx context.Context) error {
	if !SuspendAvailable() {
		return errors.New("systemctl is not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, systemctl, "suspend").CombinedOutput()
	if err != nil {
		if len(out) > 0 {
			return errors.New(string(out))
		}
		return err
	}
	return nil
}
