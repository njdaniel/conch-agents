// Command retrieval times FTS5 and vector search over synthetic records.
package main

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	_ "modernc.org/sqlite/vec"
)

const parts = 10
const queries = 200

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func pct(d []time.Duration, p float64) float64 {
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(math.Ceil(p*float64(len(s)))) - 1
	return float64(s[i].Microseconds()) / 1000
}
func report(n int, name string, d []time.Duration) {
	fmt.Printf("n=%-7d %-44s p50=%8.2fms p95=%8.2fms max=%8.2fms\n", n, name, pct(d, .5), pct(d, .95), pct(d, 1))
}
func rss() string {
	b, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS") {
			return strings.TrimSpace(l[6:])
		}
	}
	return "?"
}
func blob(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}
func dot(a, b []float32) float32 {
	var s0, s1, s2, s3 float32
	b = b[:len(a)]
	i := 0
	for ; i+4 <= len(a); i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	return s0 + s1 + s2 + s3
}

type hit struct {
	i int
	s float32
}

func scan(vs []float32, dim int, q []float32, lo, hi, k int) []hit {
	top := make([]hit, 0, k+1)
	for i := lo; i < hi; i++ {
		s := dot(q, vs[i*dim:(i+1)*dim])
		if len(top) < k || s > top[len(top)-1].s {
			j := sort.Search(len(top), func(x int) bool { return top[x].s < s })
			top = append(top, hit{})
			copy(top[j+1:], top[j:])
			top[j] = hit{i, s}
			if len(top) > k {
				top = top[:k]
			}
		}
	}
	return top
}
func size(p string) float64 {
	var t int64
	for _, s := range []string{"", "-wal"} {
		if f, e := os.Stat(p + s); e == nil {
			t += f.Size()
		}
	}
	return float64(t) / 1e6
}

func main() {
	fmt.Println("go", runtime.Version(), "GOMAXPROCS", runtime.GOMAXPROCS(0))
	for _, n := range []int{10000, 100000} {
		runN(n)
	}
}

func runN(n int) {
	r := rand.New(rand.NewSource(1))
	const V = 30000
	vocab := make([]string, V)
	for i := range vocab {
		w := make([]byte, 4+r.Intn(6))
		for j := range w {
			w[j] = byte('a' + r.Intn(26))
		}
		vocab[i] = string(w)
	}
	z := rand.NewZipf(r, 1.05, 3, V-1)
	texts := make([]string, n)
	words := make([][]uint64, n)
	bytes := 0
	for i := range texts {
		l := 15 + r.Intn(35)
		ws := make([]string, l)
		words[i] = make([]uint64, l)
		for j := range ws {
			k := z.Uint64()
			words[i][j] = k
			ws[j] = vocab[k]
		}
		texts[i] = strings.Join(ws, " ")
		bytes += len(texts[i])
	}
	dir, err := os.MkdirTemp(".", "db")
	must(err)
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "m.db")
	db, err := sql.Open("sqlite", p+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=secure_delete(1)")
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	var sv, vv string
	must(db.QueryRow("select sqlite_version(), vec_version()").Scan(&sv, &vv))
	fmt.Printf("\nsqlite %s sqlite-vec %s; n=%d avg text %d bytes\n", sv, vv, n, bytes/n)
	for _, s := range []string{
		`create table mem(id integer primary key, part int not null, k text not null, text text not null, live int not null default 1)`,
		`create index mem_part on mem(part)`,
		`create virtual table fts using fts5(k, text, content='mem', content_rowid='id', tokenize='unicode61')`,
		`insert into fts(fts, rank) values('secure-delete', 1)`,
		`create trigger ai after insert on mem begin insert into fts(rowid,k,text) values(new.id,new.k,new.text); end`,
		`create trigger ad after delete on mem begin insert into fts(fts,rowid,k,text) values('delete',old.id,old.k,old.text); end`,
	} {
		_, err := db.Exec(s)
		must(err)
	}
	ids := make([]int64, n) // random 40-bit ids, never reused
	taken := map[int64]bool{}
	for i := range ids {
		for ids[i] == 0 || taken[ids[i]] {
			ids[i] = 1 + r.Int63n(1<<40-1)
		}
		taken[ids[i]] = true
	}
	t0 := time.Now()
	for i := 0; i < n; i += 1000 {
		tx, err := db.Begin()
		must(err)
		st, err := tx.Prepare(`insert into mem(id,part,k,text) values(?,?,?,?)`)
		must(err)
		for j := i; j < i+1000 && j < n; j++ {
			pt := j % parts
			_, err := st.Exec(ids[j], pt, fmt.Sprintf("p%dp", pt), texts[j])
			must(err)
		}
		must(tx.Commit())
	}
	fmt.Printf("n=%d bulk insert+index %.0f rec/s\n", n, float64(n)/time.Since(t0).Seconds())
	db.Exec("pragma wal_checkpoint(truncate)")
	fmt.Printf("n=%d file %.1f MB (text %.1f MB)\n", n, size(p), float64(bytes)/1e6)

	mk := func() (string, int) {
		t := r.Intn(n)
		seen := map[uint64]bool{}
		var q []string
		for tries := 0; len(q) < 8 && tries < 200; tries++ {
			w := words[t][r.Intn(len(words[t]))]
			if w < 60 || seen[w] {
				continue
			}
			seen[w] = true
			q = append(q, `"`+vocab[w]+`"`)
		}
		if len(q) == 0 {
			q = []string{`"` + vocab[100] + `"`}
		}
		return strings.Join(q, " OR "), t
	}
	run := func(name string, f func(q string, pt int) int) {
		var d []time.Duration
		for i := 0; i < queries; i++ {
			q, t := mk()
			s := time.Now()
			f(q, t%parts)
			d = append(d, time.Since(s))
		}
		report(n, name, d)
	}
	read := func(rows *sql.Rows, err error) int {
		must(err)
		defer rows.Close()
		c := 0
		for rows.Next() {
			var id int
			var t string
			var b float64
			must(rows.Scan(&id, &t, &b))
			c++
		}
		must(rows.Err())
		return c
	}
	run("fts5 whole corpus is one partition", func(q string, pt int) int {
		return read(db.Query(`select m.id,m.text,f.rank from fts f join mem m on m.id=f.rowid where fts match ? and m.live=1 order by f.rank limit 20`, "text:("+q+")"))
	})
	run("fts5 1/10 partition, filter in join", func(q string, pt int) int {
		return read(db.Query(`select m.id,m.text,f.rank from fts f join mem m on m.id=f.rowid where fts match ? and m.part=? and m.live=1 order by f.rank limit 20`, "text:("+q+")", pt))
	})
	run("fts5 1/10 partition, key inside MATCH+join", func(q string, pt int) int {
		return read(db.Query(`select m.id,m.text,f.rank from fts f join mem m on m.id=f.rowid where fts match ? and m.part=? and m.live=1 order by f.rank limit 20`, fmt.Sprintf("k:p%dp AND text:(%s)", pt, q), pt))
	})
	var di, dd []time.Duration
	for i := 0; i < 100; i++ {
		id := 1<<40 + r.Int63n(1<<40)
		s := time.Now()
		_, err := db.Exec(`insert into mem(id,part,k,text) values(?,?,?,?)`, id, 0, "p0p", texts[i])
		must(err)
		di = append(di, time.Since(s))
		s = time.Now()
		_, err = db.Exec(`delete from mem where id=?`, id)
		must(err)
		dd = append(dd, time.Since(s))
	}
	report(n, "single durable insert", di)
	report(n, "single durable secure delete", dd)
	fmt.Println("rss after fts:", rss())

	for _, dim := range []int{256, 768} {
		if n > 10000 && dim > 256 {
			continue
		}
		vs := make([]float32, n*dim)
		for i := range vs {
			vs[i] = float32(r.NormFloat64())
		}
		qv := func() []float32 {
			q := make([]float32, dim)
			for i := range q {
				q[i] = float32(r.NormFloat64())
			}
			return q
		}
		for _, w := range []int{1, 2} {
			var d []time.Duration
			for i := 0; i < queries/2; i++ {
				q := qv()
				s := time.Now()
				var wg sync.WaitGroup
				for x := 0; x < w; x++ {
					wg.Add(1)
					go func() { defer wg.Done(); scan(vs, dim, q, x*n/w, (x+1)*n/w, 20) }()
				}
				wg.Wait()
				d = append(d, time.Since(s))
			}
			report(n, fmt.Sprintf("go brute force dim=%d in RAM, %d worker", dim, w), d)
		}
		// blobs read from sqlite each query: nothing cached in RAM
		_, err := db.Exec(fmt.Sprintf(`create table v%d(id integer primary key, part int, e blob)`, dim))
		must(err)
		_, err = db.Exec(fmt.Sprintf(`create virtual table z%d using vec0(part integer partition key, e float[%d] distance_metric=cosine)`, dim, dim))
		must(err)
		ts := time.Now()
		tx, err := db.Begin()
		must(err)
		// partition 0 holds a tenth of n, clustered
		for i := 0; i < n; i++ {
			b := blob(vs[i*dim : (i+1)*dim])
			_, err := tx.Exec(fmt.Sprintf(`insert into v%d values(?,?,?)`, dim), i+1, i%parts, b)
			must(err)
			{
				_, err = tx.Exec(fmt.Sprintf(`insert into z%d(rowid,part,e) values(?,?,?)`, dim), i+1, i%parts, b)
				must(err)
			}
		}
		must(tx.Commit())
		fmt.Printf("n=%d dim=%d vector inserts took %.1fs\n", n, dim, time.Since(ts).Seconds())
		var d []time.Duration
		for i := 0; i < 20; i++ {
			q := qv()
			s := time.Now()
			rows, err := db.Query(fmt.Sprintf(`select id,e from v%d`, dim))
			must(err)
			var best float32
			f := make([]float32, dim)
			for rows.Next() {
				var id int
				var b sql.RawBytes
				must(rows.Scan(&id, &b))
				for j := range f {
					f[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*j:]))
				}
				if x := dot(q, f); x > best {
					best = x
				}
			}
			rows.Close()
			d = append(d, time.Since(s))
		}
		report(n, fmt.Sprintf("go scan dim=%d of blobs read from sqlite", dim), d)
		{
			for _, all := range []bool{true, false} {
				d = nil
				for i := 0; i < 30; i++ {
					q := blob(qv())
					s := time.Now()
					var rows *sql.Rows
					if all {
						rows, err = db.Query(fmt.Sprintf(`select rowid,distance from z%d where e match ? and k=20`, dim), q)
					} else {
						rows, err = db.Query(fmt.Sprintf(`select rowid,distance from z%d where e match ? and k=20 and part=3`, dim), q)
					}
					must(err)
					for rows.Next() {
						var id int
						var x float64
						must(rows.Scan(&id, &x))
					}
					must(rows.Err())
					rows.Close()
					d = append(d, time.Since(s))
				}
				nm := "whole table"
				if !all {
					nm = "1/10 partition"
				}
				report(n, fmt.Sprintf("sqlite-vec vec0 dim=%d %s", dim, nm), d)
			}
		}
	}
	fmt.Println("rss end:", rss())
}
