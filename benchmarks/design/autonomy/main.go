// Command autonomy measures a SQLite timer loop and checks the recurrence
// rule in docs/design/autonomy.md. It is disposable, not library code.
package main

import (
	"crypto/rand"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE tasks(id TEXT PRIMARY KEY, state TEXT NOT NULL, next_due INTEGER, spec TEXT, tz TEXT, grant_id TEXT, scope TEXT);
CREATE INDEX due ON tasks(next_due) WHERE state='active';
CREATE TABLE work(id TEXT PRIMARY KEY, okind TEXT, okey TEXT, task_id TEXT, state TEXT, created INTEGER, finished INTEGER, scope TEXT, UNIQUE(okind, okey));`

const (
	tasks   = 10000
	firings = 2000
	dueSQL  = "SELECT min(next_due) FROM tasks WHERE state='active'"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func rss() string {
	b, _ := os.ReadFile("/proc/self/status")
	for line := range strings.SplitSeq(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS") {
			return strings.Join(strings.Fields(line), " ")
		}
	}
	return "VmRSS unknown"
}

func cpu() time.Duration {
	var r syscall.Rusage
	must(syscall.Getrusage(syscall.RUSAGE_SELF, &r))
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}

func p50p99(d []time.Duration) string {
	slices.Sort(d)
	return fmt.Sprintf("p50 %v, p99 %v", d[len(d)/2], d[len(d)*99/100])
}

func main() {
	parent := flag.String("dir", ".", "directory on a real disk, not tmpfs")
	flag.Parse()
	recurrence()

	dir, err := os.MkdirTemp(*parent, "autonomy-")
	must(err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "t.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate")
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) { _, err := db.Exec(q, args...); must(err) }
	exec(schema)

	now := time.Now().Unix()
	const scope = "42/channel"
	tx, err := db.Begin()
	must(err)
	for i := range tasks {
		_, err = tx.Exec("INSERT INTO tasks VALUES(?,?,?,?,?,?,?)", fmt.Sprintf("t%025d", i), "active", now+int64(i), `{"days":127,"at":"07:00"}`, "America/New_York", rand.Text(), scope)
		must(err)
	}
	must(tx.Commit())
	fmt.Println(tasks, "tasks loaded,", rss())

	due := func() { var t sql.NullInt64; must(db.QueryRow(dueSQL).Scan(&t)) }
	var d []time.Duration
	for range 5000 {
		s := time.Now()
		due()
		d = append(d, time.Since(s))
	}
	fmt.Println("due check:", p50p99(d))

	d = nil
	c, began := cpu(), time.Now()
	for range firings {
		s := time.Now()
		tx, err := db.Begin()
		must(err)
		var task string
		var at int64
		must(tx.QueryRow("SELECT id, next_due FROM tasks WHERE state='active' ORDER BY next_due LIMIT 1").Scan(&task, &at))
		work := rand.Text()
		_, err = tx.Exec("INSERT INTO work VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING", work, "schedule", fmt.Sprintf("%s/%d", task, at), task, "queued", now, nil, scope)
		must(err)
		_, err = tx.Exec("UPDATE tasks SET next_due=? WHERE id=?", at+86400, task)
		must(err)
		must(tx.Commit())
		exec("UPDATE work SET state='running' WHERE id=? AND state='queued'", work)
		exec("UPDATE work SET state='done', finished=? WHERE id=?", now, work)
		d = append(d, time.Since(s))
	}
	fmt.Printf("fire, start, finish (3 synced transactions): %s, %.0f/s, CPU %v each, %s\n",
		p50p99(d), firings/time.Since(began).Seconds(), (cpu()-c)/firings, rss())

	c = cpu()
	for range 24 * 60 {
		due()
	}
	fmt.Println("CPU for one day of due checks, one a minute:", cpu()-c)
	exec("PRAGMA wal_checkpoint(TRUNCATE)")
	exec("VACUUM")
	exec("PRAGMA wal_checkpoint(TRUNCATE)")
	fi, err := os.Stat(path)
	must(err)
	fmt.Printf("database with %d tasks and %d Work rows: %d bytes\n", tasks, firings, fi.Size())
}
