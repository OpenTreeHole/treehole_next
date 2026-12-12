package searchsyntax

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSyntax(t *testing.T) {
	good := map[string][]Clause{
		`"复旦大学" -江湾`:        {{"复旦大学", true, false}, {"江湾", false, true}},
		`食堂 “北区 自习” -"二 手"`: {{"食堂", false, false}, {"北区 自习", true, false}, {"二 手", true, true}},
		`"C++" 2026-12-01`:  {{"C++", true, false}, {"2026-12-01", false, false}},
		`"他说\"好\"" \-猫`:     {{"他说\"好\"", true, false}, {"-猫", false, false}},
		`"好" -“校 车”`:        {{"好", true, false}, {"校 车", true, true}},
	}
	for s, w := range good {
		g, e := Parse(s)
		if e != nil || len(g) != len(w) {
			t.Fatalf("%s %v", s, e)
		}
		for i := range w {
			if w[i] != g[i] {
				t.Fatal(s, g)
			}
		}
	}
	for _, s := range []string{"", "-食堂", `""`, `"a`, `"a"b`, "a - b", `a\`, strings.Repeat("一", 65), strings.Repeat("a ", 9)} {
		if _, e := Compile(s); e == nil {
			t.Fatal(s)
		}
	}
}
func TestCompile(t *testing.T) {
	q, err := Compile(`食堂 "复旦大学" -猫`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(q)
	for _, s := range []string{"must_not", "content.uni", "content.bi", "filter", "match_phrase", "must"} {
		if !strings.Contains(string(b), s) {
			t.Fatal(string(b))
		}
	}
}
