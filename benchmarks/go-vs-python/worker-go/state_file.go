//go:build !sqlite

package main

import (
	"bufio"
	"fmt"
	"os"
	"sync"
)

type fileState struct {
	mu     sync.Mutex
	f      *os.File
	claims map[string]struct{}
}

func openState(dir string) (state, map[int]int64, error) {
	f, err := os.OpenFile(dir+"/journal", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	s := &fileState{f: f, claims: map[string]struct{}{}}
	cursors := map[int]int64{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var op, key string
		var agent int
		if _, err := fmt.Sscan(sc.Text(), &op, &agent, &key); err != nil {
			continue
		}
		switch op {
		case "c":
			s.claims[fmt.Sprint(agent, " ", key)] = struct{}{}
		case "p":
			var id int64
			fmt.Sscan(key, &id)
			cursors[agent] = id
		}
	}
	return s, cursors, nil
}

func (s *fileState) claim(agent int, key string) (bool, error) {
	k := fmt.Sprint(agent, " ", key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.claims[k]; ok {
		return false, nil
	}
	if _, err := s.f.WriteString("c " + k + "\n"); err != nil {
		return false, err
	}
	s.claims[k] = struct{}{}
	return true, nil
}

func (s *fileState) write(line string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.f.WriteString(line)
	return err
}

func (s *fileState) finish(agent int, key, outcome string) error {
	return s.write(fmt.Sprintf("f %d %s %s\n", agent, key, outcome))
}

func (s *fileState) setCursor(agent int, id int64) error {
	return s.write(fmt.Sprintf("p %d %d\n", agent, id))
}

func (s *fileState) close() { _ = s.f.Close() }
