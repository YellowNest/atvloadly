package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bitxeno/atvloadly/internal/app"
	"github.com/bitxeno/atvloadly/internal/model"
	"github.com/bitxeno/atvloadly/internal/utils"
)

// setSideloadDataDir points the PlumeImpactor data directory at a temp dir for
// the current OS and returns its pairing_files directory. It mirrors the
// engine's own resolution (%APPDATA% on Windows, $XDG_CONFIG_HOME elsewhere),
// so the tests do not depend on the developer's real config directory.
func setSideloadDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", filepath.Join(dir, "AppData", "Roaming"))
		return filepath.Join(dir, "AppData", "Roaming", "PlumeImpactor", "pairing_files")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	return filepath.Join(dir, ".config", "PlumeImpactor", "pairing_files")
}

func writeJSON(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadManualDevicesFromDir(t *testing.T) {
	dir := t.TempDir()
	// A manual device (pairing file has manual + remotepairing_ip).
	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"iPhone14,4","name":"Phone","remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)
	// An mDNS-discovered device's record (no manual / no ip): must be skipped.
	writeJSON(t, dir, "BBB.json", `{"model":"AppleTV11,1","name":"AppleTV","remotepairing_udid":"BBB"}`)

	dm := newDeviceManager()
	dm.loadManualDevicesFromDir(dir)

	devices := dm.GetDevices()
	if len(devices) != 1 {
		t.Fatalf("want 1 manual device, got %d: %+v", len(devices), devices)
	}
	d := devices[0]
	if !d.Manual || d.IP != "100.65.100.37" || d.UDID != "AAA" || d.Name != "Phone" {
		t.Fatalf("unexpected manual device: %+v", d)
	}
	if d.DeviceClass != string(model.DeviceClassiPhone) {
		t.Fatalf("device class = %q", d.DeviceClass)
	}
}

func TestLoadManualDevicesConcurrentReaders(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"iPhone14,4","name":"Phone","remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)

	dm := newDeviceManager()
	dm.loadManualDevicesFromDir(dir)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			dm.loadManualDevicesFromDir(dir)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = dm.GetDevices()
		}
	}()
	wg.Wait()
	if got := dm.GetDevices(); len(got) != 1 {
		t.Fatalf("want 1 manual device after reload, got %d", len(got))
	}
}

func TestManualDeviceDedupedByDiscovered(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"iPhone14,4","name":"Phone","remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)

	dm := newDeviceManager()
	dm.loadManualDevicesFromDir(dir)
	// Simulate mDNS discovering the same UDID with a fresher IP.
	dm.devices.Store("AAA", model.Device{ID: "AAA", UDID: "AAA", Name: "Phone", IP: "192.168.1.9", Status: model.Paired})

	devices := dm.GetDevices()
	if len(devices) != 1 {
		t.Fatalf("want deduped to 1 device, got %d", len(devices))
	}
	if devices[0].IP != "192.168.1.9" {
		t.Fatalf("discovered device must win, got IP %q", devices[0].IP)
	}
}

func TestForgetDeviceRemovesPairingFilesAndEntry(t *testing.T) {
	pdir := setSideloadDataDir(t)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, pdir, "AAA.json", `{"manual":true,"remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)
	writeJSON(t, pdir, "AAA.plist", "plist")

	dm := newDeviceManager()
	dm.loadManualDevicesFromDir(pdir)
	id := utils.Md5("AAA")
	if _, ok := dm.GetDeviceByID(id); !ok {
		t.Fatalf("manual device not loaded")
	}

	if err := dm.ForgetDevice(id, "AAA"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	for _, ext := range []string{".json", ".plist"} {
		if _, err := os.Stat(filepath.Join(pdir, "AAA"+ext)); !os.IsNotExist(err) {
			t.Fatalf("%s should be deleted", ext)
		}
	}
	if _, ok := dm.GetDeviceByID(id); ok {
		t.Fatalf("device still listed after forget")
	}
}

// A discovered (non-manual) device must be removable too: forgetting clears its
// pairing file and drops its in-memory entry.
func TestForgetDeviceRemovesDiscoveredEntry(t *testing.T) {
	pdir := setSideloadDataDir(t)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, pdir, "BBB.json", `{"model":"AppleTV11,1","name":"AppleTV","remotepairing_udid":"BBB"}`)

	dm := newDeviceManager()
	id := utils.Md5("BBB")
	dm.devices.Store(id, model.Device{ID: id, UDID: "BBB", Name: "AppleTV", Status: model.Paired, Connection: model.DeviceConnectionRemote})
	if _, ok := dm.GetDeviceByID(id); !ok {
		t.Fatalf("device not stored")
	}

	if err := dm.ForgetDevice(id, "BBB"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if _, ok := dm.GetDeviceByID(id); ok {
		t.Fatalf("device still listed after forget")
	}
	if _, err := os.Stat(filepath.Join(pdir, "BBB.json")); !os.IsNotExist(err) {
		t.Fatalf("pairing json should be deleted")
	}
}

func withTunnelProbe(t *testing.T, fn func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error)) {
	t.Helper()
	previous := discoverTunnelPortFunc
	discoverTunnelPortFunc = fn
	t.Cleanup(func() { discoverTunnelPortFunc = previous })
}

func withRememberedPortProbe(t *testing.T, fn func(context.Context, string, uint16) (*PairingServiceInfo, error)) {
	t.Helper()
	previous := probeRememberedPortFunc
	probeRememberedPortFunc = fn
	t.Cleanup(func() { probeRememberedPortFunc = previous })
}

func TestPrepareManualDeviceResolvesPort(t *testing.T) {
	calls := 0
	withTunnelProbe(t, func(ctx context.Context, ip string, _ DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		if ip != "100.65.100.37" {
			t.Fatalf("unexpected ip: %s", ip)
		}
		return 49152, &PairingServiceInfo{Port: 49152, Tunnel: true}, nil
	})

	dm := newDeviceManager()
	dev := model.Device{ID: "id", IP: "100.65.100.37", UDID: "AAA", Manual: true}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if dev.Port != 49152 {
		t.Fatalf("port = %d, want 49152", dev.Port)
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1", calls)
	}
}

func TestPrepareManualDeviceNoopForDiscovered(t *testing.T) {
	calls := 0
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		return 1, nil, nil
	})
	dm := newDeviceManager()
	dev := model.Device{IP: "192.168.1.9", UDID: "BBB", Manual: false}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || dev.Port != 0 {
		t.Fatalf("discovered device must not be probed: calls=%d port=%d", calls, dev.Port)
	}
}

func TestPrepareManualDeviceReusesFreshPort(t *testing.T) {
	calls := 0
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		return 1, nil, nil
	})
	dm := newDeviceManager()
	dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true, Port: 49152, PortResolvedAt: time.Now()}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("fresh cached port must not be re-probed, calls=%d", calls)
	}
}

func TestPrepareManualDeviceReprobesExpiredPort(t *testing.T) {
	calls := 0
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		return 50000, nil, nil
	})
	// The remembered port is dead: the single-port re-check must fail so the
	// full discovery runs.
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		return nil, errors.New("stale port")
	})
	dm := newDeviceManager()
	dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true, Port: 49152, PortResolvedAt: time.Now().Add(-2 * manualPortTTL)}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || dev.Port != 50000 {
		t.Fatalf("expired port must be re-probed: calls=%d port=%d", calls, dev.Port)
	}
}

func TestPrepareManualDeviceReusesAliveRememberedPort(t *testing.T) {
	// An expired port that still answers the handshake is reused without a
	// full-range scan.
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		t.Fatal("full discovery must not run when the remembered port is alive")
		return 0, nil, nil
	})
	withRememberedPortProbe(t, func(_ context.Context, _ string, port uint16) (*PairingServiceInfo, error) {
		if port != 49152 {
			t.Fatalf("unexpected remembered port %d", port)
		}
		return &PairingServiceInfo{Port: port, Tunnel: true}, nil
	})
	dm := newDeviceManager()
	dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true, Port: 49152, PortResolvedAt: time.Now().Add(-2 * manualPortTTL)}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatal(err)
	}
	if dev.Port != 49152 || time.Since(dev.PortResolvedAt) >= manualPortTTL {
		t.Fatalf("alive remembered port must be refreshed: port=%d resolvedAt=%v", dev.Port, dev.PortResolvedAt)
	}
}

// When the remembered port does not answer and the address itself is
// unreachable (Tailscale client not connected), the full scan reports
// ErrDeviceUnreachable and PrepareManualDevice surfaces it, rather than
// swallowing it into a generic "port not found".
func TestPrepareManualDeviceReportsUnreachable(t *testing.T) {
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		return 0, nil, ErrDeviceUnreachable
	})
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		return nil, errors.New("no answer")
	})

	dm := newDeviceManager()
	dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true, Port: 49152, PortResolvedAt: time.Now().Add(-2 * manualPortTTL)}
	err := dm.PrepareManualDevice(context.Background(), &dev)
	if !errors.Is(err, ErrDeviceUnreachable) {
		t.Fatalf("want ErrDeviceUnreachable, got %v", err)
	}
}

// A transient failure on the remembered-port re-check must be retried before
// escalating to a full-range scan, so one dropped handshake on a slow relay
// does not cost a multi-second sweep.
func TestProbeRememberedPortRetriesTransientFailure(t *testing.T) {
	attempts := 0
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		attempts++
		if attempts < rememberedProbeAttempts {
			return nil, errors.New("transient handshake timeout")
		}
		return &PairingServiceInfo{Port: 49152, Tunnel: true}, nil
	})

	si, err := probeRememberedPort(context.Background(), "100.65.100.37", 49152)
	if err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if si == nil || !si.Tunnel {
		t.Fatalf("unexpected info: %+v", si)
	}
	if attempts != rememberedProbeAttempts {
		t.Fatalf("attempts = %d, want %d", attempts, rememberedProbeAttempts)
	}
}

// A remembered port that answers but is not a tunnel service must exhaust the
// retries and report failure, letting the caller fall back to a scan.
func TestProbeRememberedPortFailsWhenNotTunnel(t *testing.T) {
	attempts := 0
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		attempts++
		return &PairingServiceInfo{Port: 49152, Tunnel: false}, nil
	})

	if _, err := probeRememberedPort(context.Background(), "100.65.100.37", 49152); err == nil {
		t.Fatal("expected failure when the port is not a tunnel service")
	}
	if attempts != rememberedProbeAttempts {
		t.Fatalf("attempts = %d, want %d", attempts, rememberedProbeAttempts)
	}
}

// An already-cancelled context must not keep retrying.
func TestProbeRememberedPortHonorsContext(t *testing.T) {
	attempts := 0
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		attempts++
		return nil, errors.New("timeout")
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := probeRememberedPort(ctx, "100.65.100.37", 49152); err == nil {
		t.Fatal("expected error on cancelled context")
	}
	if attempts != 0 {
		t.Fatalf("cancelled context attempted a probe: attempts=%d", attempts)
	}
}

func TestPrepareManualDeviceErrorKeepsPortZero(t *testing.T) {
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		return 0, nil, ErrTunnelPortNotFound
	})
	dm := newDeviceManager()
	dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true}
	if err := dm.PrepareManualDevice(context.Background(), &dev); err == nil {
		t.Fatal("expected error")
	}
	if dev.Port != 0 {
		t.Fatalf("port must stay 0 on error, got %d", dev.Port)
	}
}

func TestPrepareManualDeviceConcurrentSingleProbe(t *testing.T) {
	var calls int32
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return 49152, nil, nil
	})
	dm := newDeviceManager()
	dm.manualDevices.Store(utils.Md5("AAA"), model.Device{UDID: "AAA", IP: "100.65.100.37", Manual: true})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dev := model.Device{IP: "100.65.100.37", UDID: "AAA", Manual: true}
			_ = dm.PrepareManualDevice(context.Background(), &dev)
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("concurrent prepare probed %d times, want 1", got)
	}
}

func TestIsManualDeviceAddr(t *testing.T) {
	cases := []struct {
		ip string
		ok bool
	}{
		{"192.168.1.9", true},     // RFC 1918
		{"10.0.0.5", true},        // RFC 1918
		{"172.16.4.4", true},      // RFC 1918
		{"100.64.0.1", true},      // CGNAT (Tailscale)
		{"100.65.100.37", true},   // CGNAT (Tailscale)
		{"100.127.255.254", true}, // CGNAT upper bound
		{"8.8.8.8", false},        // public
		{"100.128.0.1", false},    // just outside CGNAT
		{"127.0.0.1", false},      // loopback
		{"::1", false},            // IPv6
		{"not-an-ip", false},      // garbage
		{"", false},               // empty
	}
	for _, c := range cases {
		if got := IsManualDeviceAddr(c.ip); got != c.ok {
			t.Errorf("IsManualDeviceAddr(%q) = %v, want %v", c.ip, got, c.ok)
		}
	}
}

func TestWarmManualDevicePortResolves(t *testing.T) {
	pdir := setSideloadDataDir(t)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, pdir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","name":"AppleTV","remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)

	calls := 0
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		return 60001, &PairingServiceInfo{Port: 60001, Tunnel: true}, nil
	})

	dm := newDeviceManager()
	dm.WarmManualDevicePort("100.65.100.37")

	if calls != 1 {
		t.Fatalf("warm-up probed %d times, want 1", calls)
	}
	devices := dm.GetDevices()
	if len(devices) != 1 || devices[0].Port != 60001 {
		t.Fatalf("warm-up did not record the port: %+v", devices)
	}
}

func TestWarmManualDevicePortSkipsUnknownIP(t *testing.T) {
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		t.Fatal("must not probe an unknown device")
		return 0, nil, nil
	})
	dm := newDeviceManager()
	dm.WarmManualDevicePort("100.65.100.99") // no pairing file for this IP
}

// TestStartDeviceManagerLoadsManualDevicesWithZeroconfDisabled reproduces
// issue #261: with discovery off, saved manual-IP devices must be loaded at
// startup, not only after an explicit reload (Devices page or /api/reload).
func TestStartDeviceManagerLoadsManualDevicesWithZeroconfDisabled(t *testing.T) {
	pdir := setSideloadDataDir(t)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, pdir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","name":"AppleTV","remotepairing_ip":"100.65.100.37","remotepairing_udid":"AAA"}`)

	// Isolate the global manager and force discovery off for this test.
	previousConfig := app.Config
	app.Config = &app.Configuration{}
	app.Config.Zeroconf = false
	previousManager := deviceManager
	deviceManager = newDeviceManager()
	t.Cleanup(func() {
		deviceManager.Stop()
		deviceManager = previousManager
		app.Config = previousConfig
	})

	StartDeviceManager()

	dev, ok := deviceManager.GetDeviceByUDID("AAA")
	if !ok {
		t.Fatal("manual device not loaded at startup with zeroconf disabled")
	}
	if dev.IP != "100.65.100.37" || !dev.Manual {
		t.Fatalf("unexpected manual device: %+v", dev)
	}
}

func TestManualReloadInvalidatesPortOnIPChange(t *testing.T) {
	dm := newDeviceManager()
	dir := t.TempDir()
	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","remotepairing_ip":"192.168.1.10","remotepairing_udid":"AAA"}`)
	dm.loadManualDevicesFromDir(dir)
	id := utils.Md5("AAA")
	previous, _ := dm.manualDevices.Load(id)
	old := previous.(model.Device)
	old.Port = 49152
	old.PortResolvedAt = time.Now()
	dm.manualDevices.Store(id, old)

	// A reload at the same address keeps a valid cached port.
	dm.loadManualDevicesFromDir(dir)
	same, _ := dm.manualDevices.Load(id)
	if got := same.(model.Device); got.Port != old.Port || !got.PortResolvedAt.Equal(old.PortResolvedAt) {
		t.Fatalf("same address lost cached port: %+v", got)
	}

	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","remotepairing_ip":"192.168.1.20","remotepairing_udid":"AAA"}`)
	dm.loadManualDevicesFromDir(dir)
	changed, _ := dm.manualDevices.Load(id)
	if got := changed.(model.Device); got.IP != "192.168.1.20" || got.Port != 0 || !got.PortResolvedAt.IsZero() {
		t.Fatalf("old IP port copied to new IP: %+v", got)
	}
}

func TestManualCacheRejectsOtherIP(t *testing.T) {
	dm := newDeviceManager()
	dm.manualDevices.Store(utils.Md5("AAA"), model.Device{
		UDID: "AAA", Manual: true, IP: "192.168.1.10",
		Port: 49152, PortResolvedAt: time.Now(),
	})
	dev := model.Device{UDID: "AAA", Manual: true, IP: "192.168.1.20"}

	calls := 0
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		t.Fatal("remembered port belongs to another address")
		return nil, nil
	})
	withTunnelProbe(t, func(_ context.Context, ip string, _ DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		calls++
		if ip != dev.IP {
			t.Fatalf("unexpected probe address: %s", ip)
		}
		return 50000, &PairingServiceInfo{Port: 50000, Tunnel: true}, nil
	})
	if err := dm.PrepareManualDevice(context.Background(), &dev); err != nil {
		t.Fatal(err)
	}
	if dev.Port != 50000 || calls != 1 {
		t.Fatalf("cross-address cache hit: port=%d probes=%d", dev.Port, calls)
	}
}

func TestRememberedPortRejectsOtherIP(t *testing.T) {
	dm := newDeviceManager()
	dm.manualDevices.Store(utils.Md5("AAA"), model.Device{IP: "192.168.1.10", Port: 49152})
	dev := model.Device{UDID: "AAA", IP: "192.168.1.20"}
	if got := dm.rememberedManualPort(&dev); got != 0 {
		t.Fatalf("remembered port from other address: %d", got)
	}
}

func TestReloadDoesNotHideKnownDevice(t *testing.T) {
	dm := newDeviceManager()
	dir := t.TempDir()
	writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","remotepairing_ip":"192.168.1.10","remotepairing_udid":"AAA"}`)
	dm.loadManualDevicesFromDir(dir)
	id := utils.Md5("AAA")

	var missing atomic.Int64
	done, started := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		close(started)
		for i := 0; i < 200; i++ {
			dm.loadManualDevicesFromDir(dir)
		}
	}()
	<-started
	for {
		select {
		case <-done:
			if n := missing.Load(); n != 0 {
				t.Fatalf("known device temporarily disappeared %d times", n)
			}
			return
		default:
			if _, ok := dm.manualDevices.Load(id); !ok {
				missing.Add(1)
			}
			runtime.Gosched()
		}
	}
}

func TestLatePortProbeDoesNotReplaceNewPairing(t *testing.T) {
	for _, tt := range []struct {
		name   string
		remove bool
	}{
		{name: "address changed"},
		{name: "device removed", remove: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dm := newDeviceManager()
			dir := t.TempDir()
			writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","remotepairing_ip":"192.168.1.10","remotepairing_udid":"AAA"}`)
			dm.loadManualDevicesFromDir(dir)
			id := utils.Md5("AAA")
			value, _ := dm.manualDevices.Load(id)
			old := value.(model.Device)

			withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
				if tt.remove {
					if err := os.Remove(filepath.Join(dir, "AAA.json")); err != nil {
						return 0, nil, err
					}
				} else {
					writeJSON(t, dir, "AAA.json", `{"manual":true,"model":"AppleTV11,1","remotepairing_ip":"192.168.1.20","remotepairing_udid":"AAA"}`)
				}
				// The pairing registry changes while the old network probe is in flight.
				dm.loadManualDevicesFromDir(dir)
				return 49152, &PairingServiceInfo{Port: 49152, Tunnel: true}, nil
			})
			if err := dm.PrepareManualDevice(context.Background(), &old); err != nil {
				t.Fatal(err)
			}

			value, ok := dm.manualDevices.Load(id)
			if tt.remove {
				if ok {
					t.Fatal("late probe resurrected a removed device")
				}
				return
			}
			if !ok {
				t.Fatal("new pairing missing")
			}
			if got := value.(model.Device); got.IP != "192.168.1.20" || got.Port != 0 {
				t.Fatalf("late probe overwrote new pairing: %+v", got)
			}
		})
	}
}

func TestCancelledManualCache(t *testing.T) {
	dm := newDeviceManager()
	dev := model.Device{UDID: "AAA", Manual: true, IP: "192.0.2.10", Port: 49152, PortResolvedAt: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := dm.PrepareManualDevice(ctx, &dev); !errors.Is(err, context.Canceled) {
		t.Fatalf("cached port bypassed cancellation: %v", err)
	}
}

func TestCancelledManualScan(t *testing.T) {
	dm := newDeviceManager()
	dev := model.Device{UDID: "AAA", Manual: true, IP: "192.0.2.10"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		cancel()
		return 49152, &PairingServiceInfo{Tunnel: true}, nil
	})
	if err := dm.PrepareManualDevice(ctx, &dev); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan accepted: %v", err)
	}
	if dev.Port != 0 {
		t.Fatalf("cancelled result published port %d", dev.Port)
	}
}

func TestCancelledRememberedPortRejectsSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withRememberedPortProbe(t, func(context.Context, string, uint16) (*PairingServiceInfo, error) {
		cancel()
		return &PairingServiceInfo{Tunnel: true}, nil
	})
	if si, err := probeRememberedPort(ctx, "192.0.2.10", 49152); si != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled handshake accepted: info=%+v err=%v", si, err)
	}
}

func TestWaitingDiscoveryHonorsDeadline(t *testing.T) {
	dm := newDeviceManager()
	first := model.Device{Manual: true, UDID: "TV", IP: "192.0.2.10"}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	withTunnelProbe(t, func(context.Context, string, DiscoveryProgress) (uint16, *PairingServiceInfo, error) {
		close(entered)
		<-release
		return 49152, nil, nil
	})
	go func() { done <- dm.PrepareManualDevice(context.Background(), &first) }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	second := model.Device{Manual: true, UDID: "TV", IP: "192.0.2.10"}
	result := make(chan error, 1)
	go func() { result <- dm.PrepareManualDevice(ctx, &second) }()
	select {
	case err := <-result:
		close(release)
		if firstErr := <-done; firstErr != nil {
			t.Fatal(firstErr)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected result %v", err)
		}
	case <-time.After(time.Second):
		close(release)
		<-done
		<-result
		t.Fatal("cancelled waiter remained blocked behind active discovery")
	}
}

func TestGateStressCleanupAndIndependence(t *testing.T) {
	dm := newDeviceManager()
	release, err := dm.acquireManualPort(context.Background(), "held")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				r, err := dm.acquireManualPort(ctx, "held")
				if r != nil || !errors.Is(err, context.Canceled) {
					t.Errorf("cancelled acquire: %v", err)
					if r != nil {
						r()
					}
				}
				r, err = dm.acquireManualPort(context.Background(), "independent")
				if err != nil {
					t.Error(err)
					return
				}
				r()
			}
		}()
	}
	wg.Wait()
	release()
	if len(dm.manualPortLocks) != 0 {
		t.Fatalf("leaked %d gates", len(dm.manualPortLocks))
	}
}
