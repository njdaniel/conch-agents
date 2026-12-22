// Command longmemeval measures how often FTS5 finds the needed session.
// Usage: longmemeval path/to/longmemeval_s_cleaned.json
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type turn struct {
	Role, Content string
	HasAnswer     bool `json:"has_answer"`
}
type item struct {
	ID       string   `json:"question_id"`
	Type     string   `json:"question_type"`
	Q        string   `json:"question"`
	Ans      []string `json:"answer_session_ids"`
	Sids     []string `json:"haystack_session_ids"`
	Sessions [][]turn `json:"haystack_sessions"`
}

func must(e error) {
	if e != nil {
		panic(e)
	}
}

var wre = regexp.MustCompile(`[\p{L}\p{N}]+`)
var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a an and are as at be been but by can could did do does for from had has have how i if in is it its many me much my of on or s should so t than that the their them then there these they this to was we were what when where which who why will with would you your about am any all") {
		stop[w] = true
	}
}
func match(q string) string {
	var o []string
	for _, w := range wre.FindAllString(strings.ToLower(q), -1) {
		if !stop[w] {
			o = append(o, `"`+w+`"`)
		}
	}
	return strings.Join(o, " OR ")
}

type tally struct{ any5, all5, any10, n int }

func main() {
	f, err := os.Open(os.Args[1])
	must(err)
	var its []item
	must(json.NewDecoder(f).Decode(&its))
	for _, tok := range []string{"unicode61", "porter unicode61"} {
		for _, gran := range []string{"session", "round"} {
			for _, pooled := range []bool{false, true} {
				run(its, tok, gran, pooled)
			}
		}
	}
}

func run(its []item, tok, gran string, pooled bool) {
	db, err := sql.Open("sqlite", ":memory:")
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.Exec("pragma temp_store=memory")
	per := map[string]*tally{}
	tot := &tally{}
	docs, nd := 0, 0
	mk := func() {
		_, e := db.Exec(`drop table if exists f`)
		must(e)
		_, e = db.Exec(`create virtual table f using fts5(sid unindexed, x, tokenize='` + tok + `')`)
		must(e)
	}
	add := func(tx *sql.Tx, sid string, s []turn) {
		if gran == "session" {
			var b strings.Builder
			for _, t := range s {
				if t.Role == "user" {
					b.WriteString(t.Content + "\n")
				}
			}
			_, e := tx.Exec(`insert into f values(?,?)`, sid, b.String())
			must(e)
			docs++
			return
		}
		for _, t := range s {
			if t.Role == "user" {
				_, e := tx.Exec(`insert into f values(?,?)`, sid, t.Content)
				must(e)
				docs++
			}
		}
	}
	if pooled {
		mk()
		tx, _ := db.Begin()
		seen := map[string]bool{}
		for _, it := range its {
			for i, sid := range it.Sids {
				if !seen[sid] {
					seen[sid] = true
					add(tx, sid, it.Sessions[i])
				}
			}
		}
		must(tx.Commit())
		nd = docs
	}
	var lat []time.Duration
	for _, it := range its {
		if strings.HasSuffix(it.ID, "_abs") || len(it.Ans) == 0 {
			continue
		}
		if !pooled {
			mk()
			tx, _ := db.Begin()
			for i, sid := range it.Sids {
				add(tx, sid, it.Sessions[i])
			}
			must(tx.Commit())
		}
		s := time.Now()
		rows, e := db.Query(`select sid from f where f match ? order by rank limit 100`, match(it.Q))
		must(e)
		var top []string
		got := map[string]bool{}
		for rows.Next() {
			var sid string
			must(rows.Scan(&sid))
			if !got[sid] {
				got[sid] = true
				top = append(top, sid)
			}
		}
		must(rows.Err())
		rows.Close()
		lat = append(lat, time.Since(s))
		hits := func(k int) int {
			c := 0
			for i := 0; i < k && i < len(top); i++ {
				for _, a := range it.Ans {
					if top[i] == a {
						c++
					}
				}
			}
			return c
		}
		if per[it.Type] == nil {
			per[it.Type] = &tally{}
		}
		for _, t := range []*tally{tot, per[it.Type]} {
			t.n++
			if hits(5) > 0 {
				t.any5++
			}
			if hits(5) == len(it.Ans) {
				t.all5++
			}
			if hits(10) > 0 {
				t.any10++
			}
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p := func(a, b int) float64 { return 100 * float64(a) / float64(b) }
	if !pooled {
		nd = docs / tot.n
	}
	fmt.Printf("tok=%-17s gran=%-8s pooled=%-5v docs=%-6d q=%d any@5=%.1f all@5=%.1f any@10=%.1f p95=%.1fms\n", tok, gran, pooled, nd, tot.n, p(tot.any5, tot.n), p(tot.all5, tot.n), p(tot.any10, tot.n), float64(lat[len(lat)*95/100].Microseconds())/1000)
	var ks []string
	for k := range per {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		t := per[k]
		fmt.Printf("    %-28s n=%-4d any@5=%.1f all@5=%.1f\n", k, t.n, p(t.any5, t.n), p(t.all5, t.n))
	}
}
