package web

import (
	"fmt"
	"sync"
	"testing"

	"github.com/iAHTOH/eopds/internal/service/backup"
)

// snapshot обязан отдавать копии слайсов и указателей: иначе dropIssue,
// переписывающий backing-массив под Lock, гоняется с читателями снимка.
func TestBackupStateSnapshotDeepCopy(t *testing.T) {
	b := newBackupState()
	b.issues = []backup.Issue{{File: "copy.eopds", Level: "warn", Text: "исходный"}}
	b.result = &backup.Result{Name: "copy.eopds", Books: 1}
	b.restored = &backup.RestoreResult{Users: 2}

	snap := b.snapshot()
	snap.Issues[0].Text = "изменённый"
	snap.Result.Name = "изменённый"
	snap.Restored.Users = 99

	if b.issues[0].Text != "исходный" {
		t.Errorf("snapshot вернул общий слайс issues: %+v", b.issues)
	}
	if b.result.Name != "copy.eopds" {
		t.Errorf("snapshot вернул общий указатель result: %+v", b.result)
	}
	if b.restored.Users != 2 {
		t.Errorf("snapshot вернул общий указатель restored: %+v", b.restored)
	}

	b.dropIssue("copy.eopds")
	if len(snap.Issues) != 1 || snap.Issues[0].File != "copy.eopds" {
		t.Errorf("dropIssue изменил ранее выданный снимок: %+v", snap.Issues)
	}
}

// Параллельные snapshot/dropIssue не должны приводить к гонке данных.
func TestBackupStateSnapshotConcurrentDropIssue(t *testing.T) {
	b := newBackupState()
	const n = 200
	for i := 0; i < n; i++ {
		b.issues = append(b.issues, backup.Issue{
			File:  fmt.Sprintf("copy-%d.eopds", i),
			Level: "warn",
			Text:  "замечание",
		})
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				snap := b.snapshot()
				for _, is := range snap.Issues {
					_ = is.File
					_ = is.Text
				}
				if snap.Result != nil {
					_ = snap.Result.Name
				}
				if snap.Restored != nil {
					_ = snap.Restored.Users
				}
			}
		}()
	}

	var writers sync.WaitGroup
	for i := 0; i < n; i++ {
		writers.Add(1)
		go func(i int) {
			defer writers.Done()
			b.dropIssue(fmt.Sprintf("copy-%d.eopds", i))
			b.finishCopy(backup.Result{Name: fmt.Sprintf("copy-%d.eopds", i)}, nil)
			b.finishRestore(backup.RestoreResult{Users: i}, nil)
		}(i)
	}
	writers.Wait()
	close(stop)
	readers.Wait()
}
