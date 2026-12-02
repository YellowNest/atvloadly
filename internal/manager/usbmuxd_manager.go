package manager

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/bitxeno/atvloadly/internal/exec"
	"github.com/bitxeno/atvloadly/internal/log"
)

var usbmuxdManager = newUsbmuxdManager()

type UsbmuxdManager struct {
	isSupport bool
}

func newUsbmuxdManager() *UsbmuxdManager {
	return &UsbmuxdManager{
		isSupport: runtime.GOOS == "linux",
	}
}

func (m *UsbmuxdManager) TryWaitReady(d time.Duration) {
	_ = m.waitReadyContext(context.Background(), d)
}

func (m *UsbmuxdManager) waitReadyContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.isSupport {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (m *UsbmuxdManager) Restart() error {
	return m.restartContext(context.Background())
}

func (m *UsbmuxdManager) restartContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.isSupport {
		log.Warnf("restarting usbmuxd is only supported on Linux")
		return nil
	}

	cmd := exec.CommandContext(ctx, "/etc/init.d/usbmuxd", "restart").WithTimeout(time.Minute)
	data, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s%s", string(data), err.Error())
	}

	return nil
}
