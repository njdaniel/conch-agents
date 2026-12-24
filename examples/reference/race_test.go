//go:build race

package main

// The agent under test reports data races if the tests do.
var raceFlags = []string{"-race"}
