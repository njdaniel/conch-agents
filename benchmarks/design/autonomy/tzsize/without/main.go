// Command without is the baseline for the size of embedded time zone data.
package main

import (
	"fmt"
	"time"
)

func main() {
	loc, err := time.LoadLocation("America/New_York")
	fmt.Println(time.Now().In(loc), err)
}
