package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"usage_monitor/internal/domain/traffic"
)

var (
	ctx = context.Background()

	// base is a whole UTC hour.
	base = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	chrome = traffic.App{ID: `c:\chrome.exe`, Name: "chrome", Path: `C:\chrome.exe`}
	teams  = traffic.App{ID: `c:\teams.exe`, Name: "teams", Path: `C:\teams.exe`}
)

func openAt(t *testing.T, path string, now time.Time) *Store {
	t.Helper()
	s, err := Open(ctx, path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func openNew(t *testing.T) *Store {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "history.db"), base)
}

func use(app traffic.App, received, sent uint64) traffic.Usage {
	return traffic.Usage{App: app, Bytes: traffic.Bytes{Received: received, Sent: sent}}
}

func record(t *testing.T, s *Store, at time.Time, usage ...traffic.Usage) {
	t.Helper()
	if err := s.Record(ctx, at, usage); err != nil {
		t.Fatal(err)
	}
}

func prune(t *testing.T, s *Store, now time.Time) {
	t.Helper()
	if err := s.Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSettingsApplyToEveryConnection(t *testing.T) {
	s := openNew(t)
	for i := range maxConnections {
		conn, err := s.db.Conn(ctx) // held, so each round gets another connection
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for pragma, want := range map[string]string{
			"journal_mode": "wal", "busy_timeout": "5000", "foreign_keys": "1", "synchronous": "1",
		} {
			var got string
			if err := conn.QueryRowContext(ctx, `PRAGMA `+pragma).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("connection %d: %s = %s, want %s", i, pragma, got, want)
			}
		}
	}
}

func TestReopeningKeepsTotalsAndInstallTime(t *testing.T) {
	// Characters that mean something in a URL are ordinary in a Windows path.
	folder := filepath.Join(t.TempDir(), "50% #1 & حمزة")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "history.db")

	s := openAt(t, path, base)
	record(t, s, base, use(chrome, 100, 10))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database is not at the given path: %v", err)
	}

	s = openAt(t, path, base.Add(time.Hour))
	record(t, s, base, use(chrome, 5, 1))
	wantUsage(t, s, base, base.Add(time.Minute), use(chrome, 105, 11))

	at, err := s.InstalledAt(ctx)
	if err != nil || !at.Equal(base) {
		t.Errorf("InstalledAt = %v, %v, want %v", at, err, base)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s := openAt(t, path, base)
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()

	_, err := Open(ctx, path, time.Now)
	if err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Fatalf("Open = %v, want an error about a newer version", err)
	}
	if errors.Is(err, ErrDamaged) {
		t.Error("a newer database was reported as damaged")
	}
}

func TestOpenRefusesPathTheDriverWouldCut(t *testing.T) {
	if _, err := Open(ctx, `\\?\C:\history.db`, time.Now); err == nil {
		t.Fatal("Open accepted a path with a question mark")
	}
}

func TestOpenReportsDamagedFileAndLeavesItAlone(t *testing.T) {
	valid := filepath.Join(t.TempDir(), "valid.db")
	s := openAt(t, valid, base)
	record(t, s, base, use(chrome, 1, 1))
	s.Close()
	good, err := os.ReadFile(valid)
	if err != nil {
		t.Fatal(err)
	}
	badSchema := bytes.Clone(good)
	copy(badSchema[100:], strings.Repeat("\xff", 500)) // the schema follows the 100-byte header

	for name, content := range map[string][]byte{
		"not a database": bytes.Repeat([]byte("garbage "), 2000),
		"broken schema":  badSchema,
		"cut short":      good[:4096],
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.db")
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
			s, err := Open(ctx, path, time.Now)
			if err == nil {
				s.Close()
			}
			if !errors.Is(err, ErrDamaged) {
				t.Errorf("Open = %v, want ErrDamaged", err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, content) {
				t.Errorf("the damaged file was changed (%v)", err)
			}
		})
	}
}

func TestDamageBeyondTheStartIsReportedByTheMethodThatMeetsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s := openAt(t, path, base)
	record(t, s, base, use(chrome, 1, 1))
	var page, size int64
	if err := s.db.QueryRow(`SELECT rootpage, (SELECT page_size FROM pragma_page_size) FROM sqlite_schema WHERE name = 'usage_hour'`).Scan(&page, &size); err != nil {
		t.Fatal(err)
	}
	s.Close()

	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(bytes.Repeat([]byte{0xff}, int(size)), (page-1)*size)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}

	s = openAt(t, path, base)
	if err := s.Record(ctx, base, []traffic.Usage{use(chrome, 1, 1)}); !errors.Is(err, ErrDamaged) {
		t.Errorf("Record = %v, want ErrDamaged", err)
	}
}

func TestReadsWhileWriting(t *testing.T) {
	s := openNew(t)
	const minutes = 200

	var wg sync.WaitGroup
	done := make(chan struct{})
	for range 3 {
		wg.Go(func() {
			var last uint64
			for running := true; running; {
				select {
				case <-done:
					running = false // one more read, of the final state
				default:
				}
				usage, err := s.UsageByApp(ctx, base, base.Add(minutes*time.Minute))
				if err != nil {
					t.Error(err)
					return
				}
				var total traffic.Bytes
				for _, u := range usage {
					total = total.Add(u.Bytes)
				}
				// Each Record adds 1 for both apps, so an odd total is half a write.
				if total.Received%2 != 0 || total.Received < last {
					t.Errorf("read %d after %d", total.Received, last)
					return
				}
				last = total.Received
			}
			if last != 2*minutes {
				t.Errorf("final total = %d, want %d", last, 2*minutes)
			}
		})
	}
	for i := range minutes {
		if err := s.Record(ctx, base.Add(time.Duration(i)*time.Minute), []traffic.Usage{use(chrome, 1, 0), use(teams, 1, 0)}); err != nil {
			t.Error(err)
		}
		if i%50 == 0 {
			if err := s.Prune(ctx, base.Add(keepMinutes+time.Hour)); err != nil {
				t.Error(err)
			}
		}
	}
	close(done)
	wg.Wait()
}

func TestWritersWaitForEachOther(t *testing.T) {
	s := openNew(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 25 {
				if err := s.Record(ctx, base, []traffic.Usage{use(chrome, 1, 1)}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	wantUsage(t, s, base, base.Add(time.Minute), use(chrome, 100, 100))
}

// SQLite refuses a write in a transaction that has read something which another
// writer changed since. Writers must therefore wait before they read.
func TestTransactionThatReadsFirstCanStillWrite(t *testing.T) {
	s := openNew(t)
	var wg sync.WaitGroup
	err := s.write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM app`).Scan(&n); err != nil {
			return err
		}
		wg.Go(func() {
			if err := s.Record(ctx, base, []traffic.Usage{use(chrome, 1, 1)}); err != nil {
				t.Error(err)
			}
		})
		time.Sleep(100 * time.Millisecond) // time for Record to get in between
		return saveApp(ctx, tx, teams)
	})
	if err != nil {
		t.Error(err)
	}
	wg.Wait()
	if n := count(t, s, "app"); n != 2 {
		t.Errorf("%d apps stored, want 2", n)
	}
}
