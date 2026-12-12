package searchsyntax

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

type Request struct {
	Search    string `json:"search"`
	Mode      string `json:"mode"`
	Scope     string `json:"scope"`
	From      string `json:"from"`
	Before    string `json:"before"`
	TimeField string `json:"time_field"`
	Sort      string `json:"sort"`
	Size      int    `json:"size"`
	Cursor    string `json:"cursor,omitempty"`
}

func exact(s string) Object {
	f := "content.bi"
	if utf8.RuneCountInString(s) == 1 {
		f = "content.uni"
	}
	return Object{"match_phrase": Object{f: Object{"query": s, "slop": 0}}}
}

// OR joins groups; whitespace within one group means AND.
func advanced(r *Request) (Object, error) {
	terms, err := Parse(r.Search)
	if err != nil {
		return nil, err
	}
	groups := []Object{}
	var pos, neg []Object
	flush := func() error {
		if len(pos) == 0 {
			return errors.New("每组至少需要一个正向条件")
		}
		g := Object{"must": pos}
		if len(neg) > 0 {
			g["must_not"] = neg
		}
		groups = append(groups, Object{"bool": g})
		pos = nil
		neg = nil
		return nil
	}
	for _, t := range terms {
		switch {
		case t.Negative:
			neg = append(neg, exact(t.Text))
		case t.Quoted:
			pos = append(pos, exact(t.Text))
		case strings.HasPrefix(t.Text, "is:") || strings.HasPrefix(t.Text, "after:") || strings.HasPrefix(t.Text, "before:"):
			key, val, _ := strings.Cut(t.Text, ":")
			var dest *string
			switch key {
			case "is":
				if val == "hole" {
					val = "main"
				}
				if val != "reply" && val != "main" {
					return nil, errors.New("仅支持 is:hole 或 is:reply")
				}
				dest = &r.Scope
			case "after":
				dest = &r.From
			case "before":
				dest = &r.Before
			}
			if val == "" || (*dest != "" && *dest != val) {
				return nil, errors.New("筛选条件为空或冲突")
			}
			*dest = val
		case t.Text == "OR" || t.Text == "|":
			if err := flush(); err != nil {
				return nil, err
			}
		default:
			pos = append(pos, Object{"match": Object{"content": Object{"query": t.Text, "operator": "and"}}})
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(groups) == 1 {
		return groups[0], nil
	}
	return Object{"bool": Object{"should": groups, "minimum_should_match": 1}}, nil
}
func (r Request) Plan() (Object, error) {
	bad := errors.New("搜索参数无效")
	if strings.TrimSpace(r.Search) == "" || utf8.RuneCountInString(r.Search) > 256 || r.Size < 1 || r.Size > 50 {
		return nil, bad
	}
	var q Object
	switch r.Mode {
	case "advanced":
		var e error
		q, e = advanced(&r)
		if e != nil {
			return nil, e
		}
	case "exact":
		q = exact(r.Search)
	case "normal":
		q = Object{"match": Object{"content": r.Search}}
	default:
		return nil, bad
	}
	var filters []Object
	switch r.Scope {
	case "", "all":
	case "main", "reply":
		filters = append(filters, Object{"term": Object{"is_main": r.Scope == "main"}})
	default:
		return nil, bad
	}
	field := r.TimeField
	if field == "" {
		field = "created_at"
	}
	if field != "created_at" && field != "updated_at" {
		return nil, bad
	}
	bounds := map[string]int64{}
	for key, val := range map[string]string{"gte": r.From, "lt": r.Before} {
		if val == "" {
			continue
		}
		t, e := time.ParseInLocation("2006-01-02", val, time.FixedZone("CST", 8*3600))
		if e != nil {
			return nil, bad
		}
		bounds[key] = t.UnixMilli()
	}
	if len(bounds) == 2 && bounds["gte"] >= bounds["lt"] {
		return nil, bad
	}
	if len(bounds) > 0 {
		filters = append(filters, Object{"range": Object{field: bounds}})
	}
	sorts := []Object{{"created_at": "desc"}, {"id": "desc"}}
	b := Object{}
	switch r.Sort {
	case "", "latest":
		filters = append(filters, q)
	default:
		return nil, bad
	}
	if len(filters) > 0 {
		b["filter"] = filters
	}
	return Object{"query": Object{"bool": b}, "size": r.Size + 1, "sort": sorts, "track_total_hits": false, "_source": []string{"id", "content", "created_at", "updated_at", "is_main"}}, nil
}
