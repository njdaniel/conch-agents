package main

import (
	"fmt"
	"time"
)

// resolve turns a local date and time into an instant with RFC 5545 rules: a
// time that happens twice means the first; one that doesn't exist uses the
// offset from before the gap.
func resolve(loc *time.Location, y int, mo time.Month, d, h, m int) time.Time {
	u := time.Date(y, mo, d, h, m, 0, 0, time.UTC)
	_, before := u.Add(-26 * time.Hour).In(loc).Zone()
	_, after := u.Add(26 * time.Hour).In(loc).Zone()
	a := u.Add(-time.Duration(before) * time.Second)
	b := u.Add(-time.Duration(after) * time.Second)
	matches := func(t time.Time) bool {
		l := t.In(loc)
		return l.Day() == d && l.Hour() == h && l.Minute() == m
	}
	switch okA, okB := matches(a), matches(b); {
	case okA && okB && b.Before(a):
		return b
	case okA:
		return a
	case okB:
		return b
	default:
		return a
	}
}

// weekly fires at h:m on each weekday whose bit is set.
type weekly struct{ days, h, m int }

func (w weekly) next(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	for i := 0; i < 9; i++ {
		d := time.Date(l.Year(), l.Month(), l.Day()+i, 0, 0, 0, 0, time.UTC)
		if w.days&(1<<uint(d.Weekday())) == 0 {
			continue
		}
		if x := resolve(loc, d.Year(), d.Month(), d.Day(), w.h, w.m); x.After(t) {
			return x
		}
	}
	return time.Time{}
}

func recurrence() {
	ny, err := time.LoadLocation("America/New_York")
	must(err)
	lh, err := time.LoadLocation("Australia/Lord_Howe")
	must(err)
	show := func(name string, t time.Time) { fmt.Printf("%-34s %s\n", name, t.Format(time.RFC3339)) }
	show("New York gap, resolve", resolve(ny, 2027, 3, 14, 2, 30).In(ny))
	show("New York gap, time.Date", time.Date(2027, 3, 14, 2, 30, 0, 0, ny))
	show("New York repeat, resolve", resolve(ny, 2027, 11, 7, 1, 30).In(ny))
	show("Lord Howe 30-minute gap, resolve", resolve(lh, 2027, 10, 3, 2, 15).In(lh))

	daily := weekly{127, 2, 30}
	t := time.Date(2026, 12, 1, 0, 0, 0, 0, ny)
	days, fires := map[string]bool{}, 0
	for t.Year() < 2047 {
		t = daily.next(t, ny)
		days[t.In(ny).Format(time.DateOnly)] = true
		fires++
	}
	fmt.Printf("daily 02:30 for 20 years: %d firings on %d days\n", fires, len(days))
	const n = 200000
	start := time.Now()
	for range n {
		daily.next(t, ny)
	}
	fmt.Println("next occurrence:", time.Since(start)/n)
}
