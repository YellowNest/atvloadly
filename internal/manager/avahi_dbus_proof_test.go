//go:build linux

package manager

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/holoplot/go-avahi"
)

type lifecycleProofDaemon struct {
	conn    *dbus.Conn
	created atomic.Int64
	freed   atomic.Int64

	duplicates atomic.Int64
}

type lifecycleProofBrowser struct {
	daemon *lifecycleProofDaemon

	released atomic.Bool
}

func (b *lifecycleProofBrowser) Free() *dbus.Error {

	if !b.released.CompareAndSwap(false, true) {
		b.daemon.duplicates.Add(1)
		return dbus.MakeFailedError(fmt.Errorf("duplicate Free"))
	}
	b.daemon.freed.Add(1)

	return nil
}

func (d *lifecycleProofDaemon) allocate(iface string) (dbus.ObjectPath, *dbus.Error) {
	id := d.created.Add(1)
	path := dbus.ObjectPath(fmt.Sprintf("/Browser%d", id))
	err := d.conn.Export(
		&lifecycleProofBrowser{daemon: d},
		path, iface,
	)
	if err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	return path, nil
}

func (d *lifecycleProofDaemon) ServiceBrowserNew(
	_, _ int32, _, _ string, _ uint32,
) (dbus.ObjectPath, *dbus.Error) {
	return d.allocate("org.freedesktop.Avahi.ServiceBrowser")
}

func (d *lifecycleProofDaemon) ServiceTypeBrowserNew(
	_, _ int32, _ string, _ uint32,
) (dbus.ObjectPath, *dbus.Error) {
	return d.allocate("org.freedesktop.Avahi.ServiceTypeBrowser")
}

func TestAvahiDBusLifecycleProof(t *testing.T) {
	if os.Getenv("ATVLOADLY_DBUS_TEST") != "1" {
		t.Skip("requires an isolated D-Bus session")
	}

	daemonConn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := daemonConn.Close(); err != nil {
			t.Errorf("close daemonConn: %v", err)
		}
	}()

	reply, err := daemonConn.RequestName(
		"org.freedesktop.Avahi",
		dbus.NameFlagDoNotQueue,
	)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("cannot own Avahi name: %v, %v", reply, err)
	}

	daemon := &lifecycleProofDaemon{conn: daemonConn}

	if err := daemonConn.Export(
		daemon, "/", "org.freedesktop.Avahi.Server",
	); err != nil {
		t.Fatal(err)
	}

	client, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
	}()

	server, err := avahi.ServerNew(client)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	b := newAvahiBrowsers(server)

	if b.newServiceBrowser(-1, -1, "_test._tcp", "local") == nil {
		t.Fatal("initial service browser failed")
	}
	if b.newServiceTypeBrowser(-1, -1, "local") == nil {
		t.Fatal("initial type browser failed")
	}

	b.Close()
	b.Close()

	if daemon.created.Load() != 2 || daemon.freed.Load() != 2 {
		t.Fatalf("initial cleanup: created=%d freed=%d",
			daemon.created.Load(), daemon.freed.Load())
	}

	b.newServiceBrowser(-1, -1, "_test._tcp", "local")
	b.newServiceTypeBrowser(-1, -1, "local")

	if daemon.duplicates.Load() != 0 {
		t.Fatalf("duplicate Free calls: %d", daemon.duplicates.Load())
	}
	created := daemon.created.Load()

	freed := daemon.freed.Load()

	t.Logf("D-Bus resources: created=%d freed=%d", created, freed)

	if created != 2 || freed != 2 {
		t.Fatalf("unexpected allocation after Close: created=%d freed=%d",
			created, freed)
	}
}

func TestAvahiDBusConcurrentClose(t *testing.T) {
	if os.Getenv("ATVLOADLY_DBUS_TEST") != "1" {
		t.Skip("requires an isolated D-Bus session")
	}

	daemonConn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := daemonConn.Close(); err != nil {
			t.Errorf("close daemonConn: %v", err)
		}
	}()

	reply, err := daemonConn.RequestName(
		"org.freedesktop.Avahi",
		dbus.NameFlagDoNotQueue,
	)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("cannot own Avahi name: %v, %v", reply, err)
	}

	daemon := &lifecycleProofDaemon{conn: daemonConn}
	if err := daemonConn.Export(
		daemon, "/", "org.freedesktop.Avahi.Server",
	); err != nil {
		t.Fatal(err)
	}

	client, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
	}()

	server, err := avahi.ServerNew(client)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	b := newAvahiBrowsers(server)

	if b.newServiceBrowser(-1, -1, "_test._tcp", "local") == nil {
		t.Fatal("initial allocation failed")
	}

	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i%2 == 0 {
				b.newServiceBrowser(-1, -1, "_test._tcp", "local")
			} else {
				b.newServiceTypeBrowser(-1, -1, "local")
			}
		}(i)
	}

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			b.Close()
		}()
	}

	close(start)
	wg.Wait()
	b.Close()

	if daemon.duplicates.Load() != 0 {
		t.Fatalf("duplicate Free calls: %d", daemon.duplicates.Load())
	}
	created := daemon.created.Load()

	freed := daemon.freed.Load()

	if created != freed {
		t.Fatalf("created=%d freed=%d", created, freed)
	}

	if b.newServiceBrowser(-1, -1, "_test._tcp", "local") != nil {
		t.Fatal("allocation after Close")
	}
	if b.newServiceTypeBrowser(-1, -1, "local") != nil {
		t.Fatal("type allocation after Close")
	}
	if daemon.created.Load() != created {
		t.Fatal("unexpected D-Bus allocation after Close")
	}
}
