package main

import (
	"errors"
	"testing"

	s "treehole_next/internal/searchsyntax"
)

func TestEventReplay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ES_UNIFIED", "true")
	t.Setenv("SEARCH_QUEUE_DIR", dir)
	s.HoleChanged(42)
	failed := errors.New("bulk failed")
	if err := drain(dir, func(string, int) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	count := 0
	process := func(kind string, id int) error {
		if kind != "hole" || id != 42 {
			t.Fatalf("unexpected notification %s %d", kind, id)
		}
		count++
		if count == 1 {
			s.HoleChanged(42)
		}
		return nil
	}
	for i := 0; i < 3; i++ {
		if err := drain(dir, process); err != nil {
			t.Fatal(err)
		}
	}
	if count != 2 {
		t.Fatalf("processed %d events", count)
	}
}
