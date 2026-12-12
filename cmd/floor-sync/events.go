package main

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	s "treehole_next/internal/searchsyntax"
)

// Only acknowledge successful writes. Interrupted batches replay idempotently.
func drain(dir string, process func(string, int) error) error {
	if dir == "" {
		return nil
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	names, e := d.Readdirnames(100)
	if e != nil && e != io.EOF {
		return e
	}
	for _, name := range names {
		fields := strings.Split(name, "-")
		if len(fields) != 3 || fields[0] != "floor" && fields[0] != "hole" {
			continue
		}
		id, err := strconv.Atoi(fields[1])
		if err != nil || id <= 0 {
			continue
		}
		if err = process(fields[0], id); err != nil {
			return err
		}
		if err = os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
func events(db *sql.DB) error {
	return drain(os.Getenv("SEARCH_QUEUE_DIR"), func(kind string, id int) error {
		if kind == "floor" {
			docs, e := read(db, "f.id=?", id)
			if e != nil {
				return e
			}
			if len(docs) == 0 {
				docs[id] = s.Document{}
			}
			_, e = apply(docs, true)
			return e
		}
		last := 0
		for {
			docs, e := read(db, "f.hole_id=? AND f.id>? ORDER BY f.id LIMIT 500", id, last)
			if e != nil {
				return e
			}
			n := len(docs)
			for key := range docs {
				last = max(key, last)
			}
			if _, e = apply(docs, true); e != nil {
				return e
			}
			if n < 500 {
				return nil
			}
		}
	})
}
