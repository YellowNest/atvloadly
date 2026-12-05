package task

import (
	"sync"
	"testing"

	"github.com/bitxeno/atvloadly/internal/model"
)

func TestInvalidAccountsConcurrentAccess(t *testing.T) {
	task := new()
	task.resetInvalidAccounts()

	const iterations = 10000

	start := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(2)

	go func() {
		defer wg.Done()
		<-start

		for i := 0; i < iterations; i++ {
			task.StartInstallApps(nil, false)
		}
	}()

	go func() {
		defer wg.Done()
		<-start

		app := model.InstalledApp{
			Account: "test@example.invalid",
		}

		for i := 0; i < iterations; i++ {
			_, _ = task.InvalidAccounts[app.Account]
		}
	}()

	close(start)
	wg.Wait()
}
