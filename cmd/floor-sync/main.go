// Command floor-sync maintains the dedicated floors_v2 index. MySQL is read-only.
package main

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/go-sql-driver/mysql"
	s "treehole_next/internal/searchsyntax"
)

//go:embed mapping.json
var mapping []byte
var ctx = context.Background()
var statePath = flag.String("state", "sync.json", "private checkpoint file")

type progress struct {
	Next, High int
	Since      time.Time
	Loaded     bool
}

func (p progress) save() error {
	b, _ := json.Marshal(p)
	if err := os.WriteFile(*statePath+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(*statePath+".tmp", *statePath)
}

const projection = `SELECT f.id,f.content,f.created_at,f.updated_at,f.ranking=0,
 (NOT f.deleted AND NOT COALESCE(f.is_actual_sensitive,f.is_sensitive,0) AND h.id IS NOT NULL AND NOT h.hidden AND h.deleted_at IS NULL)
 FROM floor f LEFT JOIN hole h ON h.id=f.hole_id WHERE `

func read(db *sql.DB, where string, args ...any) (map[int]s.Document, error) {
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rows, e := db.QueryContext(c, projection+where, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	docs := map[int]s.Document{}
	for rows.Next() {
		var d s.Document
		var created, updated sql.NullTime
		var visible bool
		if e = rows.Scan(&d.ID, &d.Content, &created, &updated, &d.Main, &visible); e != nil {
			return nil, e
		}
		if visible {
			d.Created = created.Time.UnixMilli()
			d.Updated = updated.Time.UnixMilli()
			docs[d.ID] = d
		} else {
			docs[d.ID] = s.Document{}
		}
	}
	return docs, rows.Err()
}

// Compare whole ranges, including absent IDs, to catch hard deletes and changes
// to visibility that do not touch floor.updated_at.
func apply(docs map[int]s.Document, compare bool) (int, error) {
	if len(docs) == 0 {
		return 0, nil
	}
	if compare {
		ids := make([]int, 0, len(docs))
		for id := range docs {
			ids = append(ids, id)
		}
		data, _ := json.Marshal(s.Object{"ids": ids})
		var hits struct {
			Docs []struct {
				Found  bool            `json:"found"`
				Source s.Document      `json:"_source"`
				Error  json.RawMessage `json:"error"`
			} `json:"docs"`
		}
		if e := s.Call(ctx, "POST", "/_mget", data, &hits); e != nil {
			return 0, e
		}
		if len(hits.Docs) != len(ids) {
			return 0, errors.New("incomplete mget")
		}
		for i, h := range hits.Docs {
			id := ids[i]
			if len(h.Error) > 0 || h.Found && h.Source.ID != id {
				return 0, errors.New("bad mget result")
			}
			if docs[id] == h.Source {
				delete(docs, id)
			}
		}
	}
	if len(docs) == 0 {
		return 0, nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	for id, d := range docs {
		if d.ID == 0 {
			fmt.Fprintf(&body, "{\"delete\":{\"_id\":%d}}\n", id)
			continue
		}
		fmt.Fprintf(&body, "{\"index\":{\"_id\":%d}}\n", id)
		if e := enc.Encode(d); e != nil {
			return 0, e
		}
	}
	var reply struct {
		Items []map[string]struct {
			Status int
			Error  json.RawMessage
		}
	}
	if e := s.Call(ctx, "POST", "/_bulk?filter_path=items.*.status,items.*.error", body.Bytes(), &reply); e != nil {
		return 0, e
	}
	if len(reply.Items) != len(docs) {
		return 0, errors.New("incomplete bulk")
	}
	for _, item := range reply.Items {
		if len(item) != 1 {
			return 0, errors.New("invalid bulk")
		}
		for op, r := range item {
			if len(r.Error) > 0 || !(r.Status == 200 || r.Status == 201 || op == "delete" && r.Status == 404) {
				return 0, fmt.Errorf("bulk %s status %d", op, r.Status)
			}
		}
	}
	return len(docs), nil
}

func recent(db *sql.DB, p *progress) error {
	// Use the same clock and DSN location as the Go writer. MySQL NOW() may be UTC.
	now := time.Now()
	// Replay overlap for transactions that committed late. Split catch-up into small windows.
	for p.Since.Before(now) {
		end := p.Since.Add(time.Minute)
		if end.After(now) {
			end = now
		}
		docs, e := read(db, "f.updated_at >= ? AND f.updated_at < ?", p.Since, end)
		if e != nil {
			return e
		}
		if _, e = apply(docs, true); e != nil {
			return e
		}
		p.Since = end
	}
	p.Since = now.Add(-30 * time.Second)
	return p.save()
}
func run(db *sql.DB, once bool) error {
	var p progress
	data, e := os.ReadFile(*statePath)
	if os.IsNotExist(e) {
		p.Since = time.Now().Add(-time.Minute)
		if e = db.QueryRow("SELECT COALESCE(MAX(id),0) FROM floor").Scan(&p.High); e != nil {
			return e
		}
		if e = s.Call(ctx, "PUT", "", mapping, nil); e != nil {
			return e
		}
		p.Next = 1
		if e = p.save(); e != nil {
			return e
		}
	} else if e != nil {
		return e
	} else if e = json.Unmarshal(data, &p); e != nil || p.Next < 1 || p.Since.IsZero() {
		return errors.New("invalid checkpoint")
	}
	for {
		if p.Loaded {
			if e = events(db); e != nil {
				return e
			}
			if e = recent(db, &p); e != nil {
				return e
			}
			var high int
			if e = db.QueryRow("SELECT COALESCE(MAX(id),0) FROM floor").Scan(&high); e != nil {
				return e
			}
			p.High = max(high, p.High)
		}
		last := time.Now()
		changed := 0
		for p.Next <= p.High {
			end := min(p.Next+499, p.High)
			docs, err := read(db, "f.id BETWEEN ? AND ?", p.Next, end)
			if err != nil {
				return err
			}
			if p.Loaded {
				for id := p.Next; id <= end; id++ {
					if _, ok := docs[id]; !ok {
						docs[id] = s.Document{}
					}
				}
			} else {
				for id, d := range docs {
					if d.ID == 0 {
						delete(docs, id)
					}
				}
			}
			n, err := apply(docs, p.Loaded)
			if err != nil {
				return err
			}
			changed += n
			p.Next = end + 1
			if end%100000 == 0 {
				log.Printf("through=%d high=%d writes=%d", end, p.High, changed)
			}
			if p.Loaded && !once {
				time.Sleep(time.Second)
				if e = events(db); e != nil {
					return e
				}
				if time.Since(last) > 4*time.Second {
					if e = recent(db, &p); e != nil {
						return e
					}
					last = time.Now()
				}
			} else {
				time.Sleep(15 * time.Millisecond)
				if end%10000 == 0 {
					if e = p.save(); e != nil {
						return e
					}
				}
			}
		}
		p.Next = 1
		p.Loaded = true
		if e = recent(db, &p); e != nil {
			return e
		}
		if e = s.Call(ctx, "POST", "/_refresh", nil, nil); e != nil {
			return e
		}
		log.Printf("caught up through=%d writes=%d", p.High, changed)
		if once {
			return nil
		}
		time.Sleep(3 * time.Second)
	}
}
func main() {
	once := flag.Bool("once", false, "exit after one pass")
	flag.Parse()
	if os.Getenv("DB_URL") == "" || s.URL() == "" {
		log.Fatal("DB_URL and ES_V2_URL required")
	}
	db, e := sql.Open("mysql", os.Getenv("DB_URL"))
	if e != nil {
		log.Fatal("database configuration error")
	}
	db.SetMaxOpenConns(1)
	if e = run(db, *once); e != nil {
		log.Fatalf("sync stopped (%T): %v", e, e)
	}
}
