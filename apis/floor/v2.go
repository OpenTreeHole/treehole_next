package floor

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/opentreehole/go-common"
	"gorm.io/plugin/dbresolver"

	"treehole_next/config"
	s "treehole_next/internal/searchsyntax"
	"treehole_next/models"
)

// Cursors are scoped to one process, user and query. A restart requires a fresh search.
var cursors = func() cipher.AEAD {
	var key [32]byte
	rand.Read(key[:])
	b, err := aes.NewCipher(key[:])
	if err != nil {
		panic(err)
	}
	a, err := cipher.NewGCMWithRandomNonce(b)
	if err != nil {
		panic(err)
	}
	return a
}()
var searchSlots = make(chan struct{}, 32)

func SearchV2(c *fiber.Ctx) error {
	// The common request logger reads POST bodies after the handler returns.
	defer c.Request().SetBodyString("{}")
	if !config.DynamicConfig.OpenSearch.Load() {
		return common.Forbidden()
	}
	uid, err := common.GetUserID(c)
	if err != nil {
		return err
	}
	unavailable := fiber.NewError(503, "搜索暂不可用")
	if s.URL() == "" {
		return unavailable
	}
	bad := fiber.NewError(400, "搜索参数或游标无效")
	var r s.Request
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &r) != nil {
		return bad
	}
	if r.Size == 0 {
		r.Size = 10
	}
	if r.Mode == "" {
		r.Mode = "advanced"
	}
	token := r.Cursor
	r.Cursor = ""
	plan, err := r.Plan()
	if err != nil {
		return fiber.NewError(400, err.Error())
	}
	binding, _ := json.Marshal([]any{uid, r})
	var after []int64
	if token != "" {
		data, e := base64.RawURLEncoding.DecodeString(token)
		if e != nil {
			return bad
		}
		raw, e := cursors.Open(nil, nil, data, binding)
		var v []int64
		if e != nil || json.Unmarshal(raw, &v) != nil || len(v) != 3 || v[2] <= time.Now().Unix() {
			return bad
		}
		after = v[:2]
	}
	select {
	case searchSlots <- struct{}{}:
		defer func() { <-searchSlots }()
	default:
		return fiber.ErrTooManyRequests
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 4*time.Second)
	defer cancel()
	floors := models.Floors{}
	more := false
	// Bound the cost of a page when nearly every candidate is filtered.
	for round := 0; round < 4 && len(floors) < r.Size; round++ {
		limit := r.Size * 2
		plan["size"] = limit + 1
		hits, e := s.Fetch(ctx, plan, after)
		if e != nil {
			return unavailable
		}
		more = len(hits) > limit
		if more {
			hits = hits[:limit]
		}
		if len(hits) == 0 {
			break
		}
		byID, e := verifiedFloors(ctx, c, hits, false)
		if e != nil {
			return e
		}
		for i, h := range hits {
			after = h.Sort
			f := byID[h.Doc.ID]
			if f == nil {
				continue
			}
			floors = append(floors, f)
			if len(floors) == r.Size {
				more = more || i+1 < len(hits)
				break
			}
		}
		if !more {
			break
		}
	}
	next := ""
	if more {
		raw, _ := json.Marshal([]int64{after[0], after[1], time.Now().Add(15 * time.Minute).Unix()})
		next = base64.RawURLEncoding.EncodeToString(cursors.Seal(nil, nil, raw, binding))
	}
	if len(floors) > 0 {
		if err = floors.Preprocess(c); err != nil {
			return err
		}
	}
	return c.JSON(fiber.Map{"items": floors, "next_cursor": next})
}

func verifiedFloors(ctx context.Context, c *fiber.Ctx, hits []s.Hit, includeMentions bool) (map[int]*models.Floor, error) {
	if len(hits) == 0 {
		return nil, nil
	}
	ids := make([]int, len(hits))
	for i, h := range hits {
		ids[i] = h.Doc.ID
	}
	db := models.DB.WithContext(ctx).Clauses(dbresolver.Write)
	uid, e := models.FilterUserID(c)
	if e != nil {
		return nil, e
	}
	visible := models.DB.Model(&models.Hole{}).Select("id").Where("hidden = ?", false)
	if uid != 0 {
		visible = models.VisiblePublicHoleIDs(models.DB, uid)
	}
	// Keep the legacy ordinary-search mention previews, subject to the same visibility rules.
	if includeMentions {
		db = db.Preload("Mention", "deleted = ? AND COALESCE(is_actual_sensitive,is_sensitive,0)=0 AND hole_id IN (?)", false, visible)
	}
	var found models.Floors
	e = db.Where("floor.deleted = ? AND floor.hole_id IN (?)", false, visible).Find(&found, ids).Error
	if e != nil {
		return nil, fiber.NewError(503, "搜索暂不可用")
	}
	byID := map[int]*models.Floor{}
	for _, f := range found {
		byID[f.ID] = f
	}

	for _, h := range hits {
		d := h.Doc
		f := byID[d.ID]
		if f == nil || f.Sensitive() || f.Content != d.Content || d.Main != (f.Ranking == 0) || f.CreatedAt.UnixMilli() != d.Created || f.UpdatedAt.UnixMilli() != d.Updated {
			delete(byID, d.ID)
		}
	}
	return byID, nil
}

func exactEnabled() bool { return s.URL() != "" && os.Getenv("ES_V2_LEGACY_EXACT") == "true" }

// Preserve legacy inclusive Unix-second filters and offset pagination. A filtered
// hit consumes a slot, as in the original API, to avoid duplicates across pages.
func legacySearch(c *fiber.Ctx, q SearchQuery) error {
	if !config.DynamicConfig.OpenSearch.Load() {
		return common.Forbidden()
	}
	if q.Size == 0 {
		q.Size = 10
	}
	if q.Offset < 0 || q.Offset > 10000-q.Size {
		return fiber.ErrBadRequest
	}
	var plan s.Object
	if q.Accurate {
		r := s.Request{Search: q.Search, Mode: "exact", Size: q.Size}
		var err error
		plan, err = r.Plan()
		if err != nil {
			return fiber.ErrBadRequest
		}
		plan["sort"] = []s.Object{{"updated_at": "desc"}, {"id": "desc"}}
	} else {
		// The old index had only content with the IK search analyzer and boolean similarity.
		plan = s.Object{
			"query":            s.Object{"match": s.Object{"content": q.Search}},
			"track_total_hits": false,
			"sort":             []s.Object{{"_score": "desc"}, {"updated_at": "desc"}, {"id": "desc"}},
			"highlight":        s.Object{"pre_tags": []string{models.HighlightBegin}, "post_tags": []string{models.HighlightEnd}, "fields": s.Object{"content": s.Object{"number_of_fragments": 0}}},
		}
	}
	bounds := s.Object{}
	if q.StartTime != nil {
		bounds["gte"] = time.Unix(*q.StartTime, 0).UnixMilli()
	}
	if q.EndTime != nil {
		bounds["lte"] = time.Unix(*q.EndTime, 0).UnixMilli()
	}
	if len(bounds) > 0 {
		plan["post_filter"] = s.Object{"range": s.Object{"updated_at": bounds}}
	}
	plan["from"] = q.Offset
	plan["size"] = q.Size

	select {
	case searchSlots <- struct{}{}:
		defer func() { <-searchSlots }()
	default:
		return fiber.ErrTooManyRequests
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 4*time.Second)
	defer cancel()
	hits, e := s.Ranked(ctx, plan)
	if e != nil {
		return fiber.NewError(503, "搜索暂不可用")
	}
	byID, e := verifiedFloors(ctx, c, hits, !q.Accurate)
	if e != nil {
		return e
	}
	floors := models.Floors{}
	for _, h := range hits {
		if f := byID[h.Doc.ID]; f != nil {
			floors = append(floors, f)
		}
	}
	if len(floors) == 0 {
		return c.JSON(models.HighlightedFloors{})
	}
	if !q.Accurate {
		if err := floors.Preprocess(c); err != nil {
			return err
		}
		result := make(models.HighlightedFloors, 0, len(floors))
		for _, h := range hits {
			f := byID[h.Doc.ID]
			if f == nil {
				continue
			}
			text := f.Content
			if fragments := h.Highlight["content"]; len(fragments) > 0 && f.Content == h.Doc.Content {
				text = fragments[0]
			}
			result = append(result, &models.HighlightedFloor{Floor: f, HighlightedContent: text})
		}
		return c.JSON(result)
	}
	result, e := models.PreprocessAndHighlight(c, floors, q.Search)
	if e != nil {
		return e
	}
	return c.JSON(result)
}
