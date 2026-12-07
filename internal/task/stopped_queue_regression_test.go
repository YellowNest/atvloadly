package task

import (
	"testing"

	"github.com/bitxeno/atvloadly/internal/model"
)

func TestStoppedTaskRejectsInstallBatch(t *testing.T) {
	task := new()
	task.Stop()
	app := model.InstalledApp{}
	app.ID = 1
	if got := task.StartInstallApps([]model.InstalledApp{app}, false); got != 0 {
		t.Fatalf("queued %d apps after Stop", got)
	}
	if len(task.InstallAppQueue) != 0 || task.isInstalling(1) || task.currentBatch != nil {
		t.Fatal("stopped task retained installation state")
	}
}
