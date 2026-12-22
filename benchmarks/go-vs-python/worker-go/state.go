package main

type state interface {
	claim(agent int, key string) (bool, error)
	finish(agent int, key, outcome string) error
	setCursor(agent int, id int64) error
	close()
}
