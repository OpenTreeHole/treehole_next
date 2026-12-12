package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	s "treehole_next/internal/searchsyntax"
	. "treehole_next/models"
)

func TestSearchV2(t *testing.T) {
	old := DB
	DB = old.Begin()
	require.NoError(t, DB.Error)
	t.Cleanup(func() { DB.Rollback(); DB = old })
	require.NoError(t, DB.Create(&UserContentFilter{UserID: 1}).Error)
	require.NoError(t, DB.Create(&UserHiddenDivision{UserID: 1, DivisionID: 2}).Error)
	var hits []s.Hit
	var ids []int
	for i := 0; i < 7; i++ {
		h := Hole{DivisionID: 1, Hidden: i == 1}
		if i == 0 {
			h.DivisionID = 2
		}
		require.NoError(t, DB.Create(&h).Error)
		f := Floor{Content: "北区食堂", HoleID: h.ID, UserID: 1, Deleted: i == 2, IsSensitive: i == 3}
		require.NoError(t, DB.Create(&f).Error)
		d := s.Document{ID: f.ID, Content: f.Content, Created: f.CreatedAt.UnixMilli(), Updated: f.UpdatedAt.UnixMilli(), Main: true}
		if i == 4 {
			d.Content = "已编辑"
		}
		hits = append(hits, s.Hit{Doc: d, Sort: []int64{d.Created, int64(f.ID)}})
		ids = append(ids, f.ID)
	}
	// The ordinary endpoint keeps visible mentions only.
	for _, i := range []int{0, 1, 2, 3, 6} {
		require.NoError(t, DB.Exec("INSERT INTO floor_mention (floor_id,mention_id) VALUES (?,?)", ids[5], ids[i]).Error)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var query struct {
			After     []int64 `json:"search_after"`
			Size      int
			Highlight map[string]any
			Sort      []map[string]string
			From      int
		}
		json.NewDecoder(r.Body).Decode(&query)
		if query.Highlight != nil {
			if len(query.Sort) != 3 || query.Sort[0]["_score"] != "desc" || query.Sort[1]["updated_at"] != "desc" || query.Sort[2]["id"] != "desc" || query.From != 2 {
				t.Error("legacy ranking or offset changed")
			}
			ranked := []Map{}
			for _, h := range hits {
				ranked = append(ranked, Map{"_source": h.Doc, "sort": []any{1.25, h.Doc.Updated, h.Doc.ID}, "highlight": Map{"content": []string{"北区<em>食堂</em>"}}})
			}
			json.NewEncoder(w).Encode(Map{"hits": Map{"hits": ranked}})
			return
		}
		start := 0
		if len(query.After) == 2 {
			start = int(query.After[1]) - ids[0] + 1
		}
		json.NewEncoder(w).Encode(Map{"hits": Map{"hits": hits[start:min(start+query.Size, len(hits))]}})
	}))
	defer server.Close()
	t.Setenv("ES_V2_URL", server.URL)
	const path = "/api/v2/floors/search"
	body := Map{"search": `"食堂"`, "size": 1}
	first := testAPI(t, "post", path, 200, body)
	require.Len(t, first["items"], 1)
	require.Equal(t, float64(ids[5]), first["items"].([]any)[0].(map[string]any)["id"])
	body["cursor"] = first["next_cursor"]
	second := testAPI(t, "post", path, 200, body)
	require.Equal(t, float64(ids[6]), second["items"].([]any)[0].(map[string]any)["id"])
	require.Empty(t, second["next_cursor"])
	body["search"] = "other"
	testCommon(t, "post", path, 400, body)
	t.Setenv("ES_V2_LEGACY_EXACT", "true")
	for _, method := range []string{"get", "post"} {
		legacy := testAPIArray(t, method, "/api/floors/search?accurate=true&search=食堂&size=10", 200)
		require.Len(t, legacy, 2)
		require.Equal(t, "北区<em>食堂</em>", legacy[0]["highlighted_content"])
	}
	t.Setenv("ES_UNIFIED", "true")
	for _, route := range []string{"/api/floors/search?search=食堂&offset=2", "/api/floors?s=食堂&start_floor=2&length=10"} {
		ranked := testAPIArray(t, "get", route, 200)
		require.Len(t, ranked, 2)
		require.Equal(t, float64(ids[5]), ranked[0]["id"])
		require.Equal(t, "北区<em>食堂</em>", ranked[0]["highlighted_content"])
		require.Len(t, ranked[0]["mention"], 1)
	}
	body["cursor"] = "broken"
	testCommon(t, "post", path, 400, body)
}

func TestLocalSearchIndex(t *testing.T) {
	if os.Getenv("LOCAL_SEARCH_LAB") != "1" {
		t.Skip("requires local sync fixture")
	}
	t.Setenv("ES_V2_URL", "http://127.0.0.1:19426")
	plan, e := (s.Request{Search: `"学食" -江湾 is:hole`, Mode: "advanced", Size: 10}).Plan()
	require.NoError(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
	defer cancel()
	hits, e := s.Fetch(ctx, plan, nil)
	require.NoError(t, e)
	require.Len(t, hits, 1)
	require.Equal(t, 2, hits[0].Doc.ID)
}
