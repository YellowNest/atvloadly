package service

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bitxeno/atvloadly/internal/manager"
)

func setModTime(t *testing.T, path string, age time.Duration) {
	t.Helper()
	modTime := time.Now().Add(-age)
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveStaleTempFiles(t *testing.T) {
	dataDir := setTestDataDir(t)
	tmpDir := filepath.Join(dataDir, "tmp")

	staleIPA := writeTestFile(t, filepath.Join(tmpDir, "install_url_1.ipa"))
	setModTime(t, staleIPA, 25*time.Hour)
	staleIcon := writeTestFile(t, filepath.Join(tmpDir, "install_url_1.png"))
	setModTime(t, staleIcon, 48*time.Hour)
	recent := writeTestFile(t, filepath.Join(tmpDir, "app_2.ipa"))
	setModTime(t, recent, 23*time.Hour)

	nested := writeTestFile(t, filepath.Join(tmpDir, "sub", "app_3.ipa"))
	setModTime(t, nested, 48*time.Hour)
	subDir := filepath.Join(tmpDir, "sub")
	setModTime(t, subDir, 48*time.Hour)

	// The link itself is recent; its target is an old file outside tmp.
	target := writeTestFile(t, filepath.Join(t.TempDir(), "outside.ipa"))
	setModTime(t, target, 48*time.Hour)
	link := filepath.Join(tmpDir, "link.ipa")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	removed, err := RemoveStaleTempFiles()
	if err != nil {
		t.Fatalf("RemoveStaleTempFiles: %v", err)
	}
	if removed != 2 {
		t.Errorf("removed %d files, want 2", removed)
	}
	for _, path := range []string{staleIPA, staleIcon} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("stale file %s was kept: %v", path, err)
		}
	}
	for _, path := range []string{recent, subDir, nested, link, target} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
}

func TestRemoveStaleTempFilesMissingDirectory(t *testing.T) {
	dataDir := setTestDataDir(t)
	if err := os.Remove(filepath.Join(dataDir, "tmp")); err != nil {
		t.Fatal(err)
	}

	removed, err := RemoveStaleTempFiles()
	if err != nil || removed != 0 {
		t.Fatalf("RemoveStaleTempFiles = %d, %v; want 0, nil", removed, err)
	}
}

func TestRemoveStaleTempFilesKeepsReservedFiles(t *testing.T) {
	dataDir := setTestDataDir(t)
	tmpDir := filepath.Join(dataDir, "tmp")

	queued := writeTestFile(t, filepath.Join(tmpDir, "queued_app.ipa"))
	setModTime(t, queued, 48*time.Hour)

	// A queued installation still owns its upload even after the abandoned
	// age: the sweep keeps it until the task releases it.
	manager.ReserveUploadTempFiles(queued)
	if removed, err := RemoveStaleTempFiles(); err != nil || removed != 0 {
		t.Fatalf("RemoveStaleTempFiles = %d, %v; want 0, nil", removed, err)
	}
	if _, err := os.Lstat(queued); err != nil {
		t.Fatalf("reserved file was removed: %v", err)
	}

	manager.ReleaseUploadTempFiles(queued)
	if removed, err := RemoveStaleTempFiles(); err != nil || removed != 1 {
		t.Fatalf("RemoveStaleTempFiles = %d, %v; want 1, nil", removed, err)
	}
	if _, err := os.Lstat(queued); !os.IsNotExist(err) {
		t.Fatalf("released file was kept: %v", err)
	}
}

func TestRemoveStaleTempFilesSharedReservation(t *testing.T) {
	dataDir := setTestDataDir(t)
	path := writeTestFile(t, filepath.Join(dataDir, "tmp", "shared.ipa"))
	setModTime(t, path, 48*time.Hour)

	manager.ReserveUploadTempFiles(path)
	manager.ReserveUploadTempFiles(path)
	manager.ReleaseUploadTempFiles(path)
	defer manager.ReleaseUploadTempFiles(path)

	if removed, err := RemoveStaleTempFiles(); err != nil || removed != 0 {
		t.Fatalf("shared upload sweep = %d, %v; want 0, nil", removed, err)
	}
	manager.CleanUnreservedUploadTempFiles(path)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("rejected request removed a shared upload: %v", err)
	}
	manager.ReleaseUploadTempFiles(path)
	if removed, err := RemoveStaleTempFiles(); err != nil || removed != 1 {
		t.Fatalf("released upload sweep = %d, %v; want 1, nil", removed, err)
	}
}

func TestRemoveStaleTempFilesConcurrentReservations(t *testing.T) {
	dataDir := setTestDataDir(t)
	path := writeTestFile(t, filepath.Join(dataDir, "tmp", "concurrent.ipa"))
	setModTime(t, path, 48*time.Hour)
	manager.ReserveUploadTempFiles(path)
	defer manager.ReleaseUploadTempFiles(path)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				manager.ReserveUploadTempFiles(path)
				manager.ReleaseUploadTempFiles(path)
				manager.CleanUnreservedUploadTempFiles(path)
				if removed, err := RemoveStaleTempFiles(); err != nil || removed != 0 {
					t.Errorf("active upload sweep = %d, %v; want 0, nil", removed, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("active upload was removed: %v", err)
	}
}
