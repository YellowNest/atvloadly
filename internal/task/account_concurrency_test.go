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
			task.markAccountInvalid(app.Account)
			task.isAccountInvalid(app.Account)
		}
	}()

	close(start)
	wg.Wait()
}

func TestInvalidAccountsLifecycle(t *testing.T) {
	task := new()

	const account = "test@example.invalid"
	const other = "other@example.invalid"

	if task.isAccountInvalid(account) {
		t.Fatal("new task contains invalid account")
	}

	task.markAccountInvalid(account)

	if !task.isAccountInvalid(account) {
		t.Fatal("invalid account was not recorded")
	}

	if task.isAccountInvalid(other) {
		t.Fatal("unrelated account marked invalid")
	}

	task.resetInvalidAccounts()

	if task.isAccountInvalid(account) {
		t.Fatal("reset did not clear invalid account")
	}

	task.markAccountInvalid(account)

	if !task.isAccountInvalid(account) {
		t.Fatal("account cannot be recorded after reset")
	}
}
