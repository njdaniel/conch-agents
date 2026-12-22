// Command deletion checks whether deleted text survives in the database file.
package main

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"

	_ "modernc.org/sqlite"
	_ "modernc.org/sqlite/vec"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func ex(db *sql.DB, s string, a ...any) { _, e := db.Exec(s, a...); must(e) }

func main() {
	word := "zqsentinelqz"
	vec := make([]byte, 0)
	for i := 0; i < 64; i++ {
		vec = binary.LittleEndian.AppendUint32(vec, math.Float32bits(0.123456+float32(i)*0.0131))
	}
	for _, sec := range []bool{false, true} {
		os.RemoveAll("t")
		os.Mkdir("t", 0o700)
		db, e := sql.Open("sqlite", "t/a.db?_pragma=journal_mode(WAL)")
		must(e)
		db.SetMaxOpenConns(1)
		v := 0
		if sec {
			v = 1
		}
		ex(db, fmt.Sprintf("pragma secure_delete=%d", v))
		ex(db, `create table mem(id integer primary key, text text)`)
		ex(db, `create virtual table fts using fts5(text, content='mem', content_rowid='id')`)
		ex(db, fmt.Sprintf(`insert into fts(fts,rank) values('secure-delete',%d)`, v))
		ex(db, `create trigger ai after insert on mem begin insert into fts(rowid,text) values(new.id,new.text); end`)
		ex(db, `create trigger ad after delete on mem begin insert into fts(fts,rowid,text) values('delete',old.id,old.text); end`)
		ex(db, `create virtual table z using vec0(e float[64])`)
		ex(db, `create table b(id integer primary key, e blob)`)
		for i := 1; i <= 2000; i++ {
			t := fmt.Sprintf("filler text number%d alpha beta gamma %s", i, strings.Repeat("x", i%50))
			b := bytes.Repeat([]byte{byte(i), 1, 2, 60}, 64)
			if i == 1000 {
				t = "the secret " + word + " here"
				b = vec
			}
			ex(db, `insert into mem values(?,?)`, i, t)
			ex(db, `insert into z(rowid,e) values(?,?)`, i, b)
			ex(db, `insert into b values(?,?)`, i, b)
		}
		look := func(when string) {
			for _, f := range []string{"t/a.db", "t/a.db-wal"} {
				d, _ := os.ReadFile(f)
				fmt.Printf("secure=%v %-28s %-11s text-row=%v index-term=%v vector-copies=%d\n", sec, when, f, bytes.Contains(d, []byte("secret "+word)), bytes.Contains(d, []byte(word[3:])), bytes.Count(d, vec[16:120]))
			}
		}
		for _, q := range []string{`delete from mem where id=1000`, `delete from z where rowid=1000`, `delete from b where id=1000`} {
			ex(db, q)
		}
		look("after delete")
		ex(db, `pragma wal_checkpoint(truncate)`)
		look("after checkpoint(truncate)")
		ex(db, `vacuum`)
		ex(db, `pragma wal_checkpoint(truncate)`)
		look("after vacuum")
		db.Close()
	}
	os.RemoveAll("t")
}
