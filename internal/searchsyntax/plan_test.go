package searchsyntax

import "testing"

func TestOptions(t *testing.T) {
	r := Request{Mode: "advanced", Search: "食堂", Size: 10}
	for _, s := range []string{"OR 猫", "猫 OR", "猫 OR -狗", "-狗 | 猫", "猫 OR OR 狗"} {
		r.Search = s
		if _, e := r.Plan(); e == nil {
			t.Fatal(s)
		}
	}
	r.Search = "猫 OR 狗"
	r.Scope = "main"
	r.From = "2026-12-01"
	r.Before = "2026-12-02"
	if _, e := r.Plan(); e != nil {
		t.Fatal(e)
	}
	r.Before = r.From
	if _, e := r.Plan(); e == nil {
		t.Fatal("empty interval")
	}
}
func TestInline(t *testing.T) {
	r := Request{Mode: "advanced", Size: 10}
	for _, s := range []string{"猫 is:hole is:reply", "猫 after:bad", "猫 after:2026-12-02 before:2026-12-01", "猫 is:unknown", "is:reply"} {
		r.Search = s
		if _, e := r.Plan(); e == nil {
			t.Fatal(s)
		}
	}
	r.Search = "猫 is:hole after:2026-12-01"
	if _, e := r.Plan(); e != nil {
		t.Fatal(e)
	}
}
