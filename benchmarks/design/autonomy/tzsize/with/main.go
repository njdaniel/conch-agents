// Command with is the same program with time zone data embedded.
package main

import (
	"fmt"
	"time"
	_ "time/tzdata"
)

func main() {
	loc, err := time.LoadLocation("America/New_York")
	fmt.Println(time.Now().In(loc), err)
}
