package task

import (
	"sync"
	"testing"

	"github.com/bitxeno/atvloadly/internal/app"
)

func TestSchedulerPreservesValidSchedule(t *testing.T) {
	previous := app.Settings
	settings := &app.SettingsConfiguration{}
	settings.Task.CrodTime = "0,30 3-6 * * *"
	settings.Task.Enabled = true
	app.Settings = settings
	defer func() { app.Settings = previous }()

	tk := new()
	defer tk.Stop()

	if err := tk.RunSchedule(); err != nil {
		t.Fatal(err)
	}

	original := tk.c

	settings.Task.CrodTime = "invalid cron expression"

	if err := tk.RunSchedule(); err == nil {
		t.Fatal("invalid schedule was accepted")
	}

	if tk.c != original {
		t.Fatal("invalid configuration discarded the existing schedule")
	}
}

func TestSchedulerConcurrentStop(t *testing.T) {
	previous := app.Settings
	settings := &app.SettingsConfiguration{}
	settings.Task.CrodTime = "0,30 3-6 * * *"
	app.Settings = settings
	defer func() { app.Settings = previous }()

	tk := new()

	if err := tk.RunSchedule(); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tk.Stop()
		}()
	}

	close(start)
	wg.Wait()

	if tk.c != nil {
		t.Fatal("scheduler remains active after Stop")
	}
}
