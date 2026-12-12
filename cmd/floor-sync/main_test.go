package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "treehole_next/internal/searchsyntax"
)

func TestBulkFailuresAndResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cursor.json")
	old := *statePath
	*statePath = path
	defer func() { *statePath = old }()
	p := progress{Next: 1, High: 2, Since: time.Now()}
	if err := p.save(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reply string
		ok    bool
	}{
		{`{"items":[{"index":{"status":200}},{"index":{"status":429,"error":{"type":"rejected"}}}]}`, false},
		{`{"items":[{"index":{"status":201}}]}`, false},
		{`{"items":[{"index":{"status":200}},{"index":{"status":201}}]}`, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/floors_v2/_bulk" || !strings.Contains(string(body), `"_id":1`) || !strings.Contains(string(body), `"_id":2`) {
				t.Error("unexpected bulk target")
			}
			io.WriteString(w, tc.reply)
		}))
		t.Setenv("ES_V2_URL", server.URL)
		n, err := apply(map[int]s.Document{1: {ID: 1}, 2: {ID: 2}}, false)
		server.Close()
		if (err == nil) != tc.ok {
			t.Fatalf("unexpected result %d %v", n, err)
		}
		if err == nil {
			p.Next += n
			if e := p.save(); e != nil {
				t.Fatal(e)
			}
		}
		var restored progress
		raw, e := os.ReadFile(path)
		if e != nil || json.Unmarshal(raw, &restored) != nil || restored.Next != p.Next {
			t.Fatal("checkpoint")
		}
	}
	if p.Next != 3 {
		t.Fatal(p.Next)
	}
}
