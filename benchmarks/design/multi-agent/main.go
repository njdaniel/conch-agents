// Command multiagent measures what delegation costs without a model:
// durable rows for a parent and its children, and goroutines that wait.
// Disposable. Not a starting point for library code.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	rounds   = 200
	children = 10000
	blob     = 2048 // bytes in each child row, twice; the design stores no text
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	runtime.GOMAXPROCS(2)
	dir, err := os.MkdirTemp(".", "db-") // the current disk, not a RAM-backed temp folder
	must(err)
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "w.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE work(id INTEGER PRIMARY KEY, parent INT, state TEXT, tokens INT, a BLOB, b BLOB);
		CREATE INDEX work_parent ON work(parent, state)`)
	must(err)

	for _, n := range []int{1, 2, 4, 8} {
		times := make([]time.Duration, rounds)
		for i := range times {
			times[i] = tree(db, n)
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		fmt.Printf("%d children: p50 %.2f ms, p95 %.2f ms\n", n, ms(times[rounds/2]), ms(times[rounds*95/100]))
	}
	waiting()
}

// tree inserts a waiting parent and n children in one transaction, moves each
// child to running and done in its own transactions, then ends the parent.
func tree(db *sql.DB, n int) time.Duration {
	start := time.Now()
	data := make([]byte, blob)
	tx, err := db.Begin()
	must(err)
	res, err := tx.Exec(`INSERT INTO work(parent, state, tokens) VALUES(0, 'waiting', 20000)`)
	must(err)
	parent, err := res.LastInsertId()
	must(err)
	ids := make([]int64, n)
	for i := range ids {
		res, err := tx.Exec(`INSERT INTO work(parent, state, tokens, a) VALUES(?, 'queued', 2000, ?)`, parent, data)
		must(err)
		ids[i], err = res.LastInsertId()
		must(err)
	}
	must(tx.Commit())
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.Exec(`UPDATE work SET state = 'running' WHERE id = ? AND state = 'queued'`, id)
			must(err)
			_, err = db.Exec(`UPDATE work SET state = 'done', b = ? WHERE id = ? AND state = 'running'`, data, id)
			must(err)
		}()
	}
	wg.Wait()
	_, err = db.Exec(`UPDATE work SET state = 'done' WHERE id = ? AND state = 'waiting'`, parent)
	must(err)
	return time.Since(start)
}

// waiting measures goroutines blocked on a child context, then cancels them all.
func waiting() {
	runtime.GC()
	before := pssKiB()
	ctx, cancel := context.WithCancel(context.Background())
	var up, done sync.WaitGroup
	up.Add(children)
	done.Add(children)
	for range children {
		go func() {
			defer done.Done()
			c, stop := context.WithCancel(ctx)
			defer stop()
			up.Done()
			<-c.Done()
		}()
	}
	up.Wait()
	after := pssKiB()
	start := time.Now()
	cancel()
	done.Wait()
	fmt.Printf("%d blocked goroutines: %.2f KiB each, all cancelled in %.1f ms\n",
		children, float64(after-before)/children, ms(time.Since(start)))
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// pssKiB reads this process's proportional set size. Linux only.
func pssKiB() int {
	b, err := os.ReadFile("/proc/self/smaps_rollup")
	must(err)
	for line := range strings.Lines(string(b)) {
		var k int
		if _, err := fmt.Sscanf(line, "Pss: %d kB", &k); err == nil {
			return k
		}
	}
	log.Fatal("no Pss in smaps_rollup")
	return 0
}
