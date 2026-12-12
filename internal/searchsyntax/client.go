package searchsyntax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type Document struct {
	ID      int    `json:"id"`
	Content string `json:"content"`
	Created int64  `json:"created_at"`
	Updated int64  `json:"updated_at"`
	Main    bool   `json:"is_main"`
}

func URL() string { return strings.TrimRight(os.Getenv("ES_V2_URL"), "/") }

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func Call(ctx context.Context, method, path string, data []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, URL()+"/floors_v2"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("ES status %d", resp.StatusCode)
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out)
}

func Unified() bool { return os.Getenv("ES_UNIFIED") == "true" }

type Hit struct {
	Highlight map[string][]string `json:"highlight,omitempty"`
	Doc       Document            `json:"_source"`
	Sort      []int64             `json:"sort"`
}

// Offset clients do not consume sort keys. In particular _score can be fractional.
type rankedHit struct {
	Doc       Document            `json:"_source"`
	Highlight map[string][]string `json:"highlight"`
}

func Ranked(ctx context.Context, plan Object) ([]Hit, error) {
	raw, e := fetch[rankedHit](ctx, plan)
	if e != nil {
		return nil, e
	}
	hits := make([]Hit, len(raw))
	for i, h := range raw {
		if h.Doc.ID <= 0 {
			return nil, errors.New("invalid hit")
		}
		hits[i] = Hit{Doc: h.Doc, Highlight: h.Highlight}
	}
	return hits, nil
}

func fetch[T any](ctx context.Context, plan Object) ([]T, error) {
	plan["timeout"] = "2s"
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	var page struct {
		Timeout bool `json:"timed_out"`
		Hits    struct {
			Hits []T `json:"hits"`
		} `json:"hits"`
	}
	if err = Call(ctx, "POST", "/_search?allow_partial_search_results=false", data, &page); err != nil {
		return nil, err
	}
	if page.Timeout || page.Hits.Hits == nil {
		return nil, errors.New("incomplete search")
	}
	return page.Hits.Hits, nil
}

func Fetch(ctx context.Context, plan Object, after []int64) ([]Hit, error) {
	if len(after) > 0 {
		plan["search_after"] = after
	}
	hits, err := fetch[Hit](ctx, plan)
	if err != nil {
		return nil, err
	}
	for _, h := range hits {
		if len(h.Sort) != 2 || h.Sort[0] != h.Doc.Created || h.Sort[1] != int64(h.Doc.ID) || h.Doc.ID < 1 {
			return nil, errors.New("invalid hit")
		}
	}
	return hits, nil
}
