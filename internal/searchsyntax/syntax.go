// Package searchsyntax implements the opt-in advanced query language.
// It never forwards an arbitrary user expression to the ES query parser.
package searchsyntax

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Clause struct {
	Text     string
	Quoted   bool
	Negative bool
}

func Parse(s string) ([]Clause, error) {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 256 {
		return nil, errors.New("查询无效或超过 256 字符")
	}
	rs := []rune(s)
	var terms []Clause
	positive := false
	for i := 0; i < len(rs); {
		if unicode.IsSpace(rs[i]) {
			i++
			continue
		}
		var term Clause
		if rs[i] == '-' {
			term.Negative = true
			i++
			if i == len(rs) || unicode.IsSpace(rs[i]) {
				return nil, errors.New("减号后请紧跟排除词")
			}
		}
		var closing rune
		switch rs[i] {
		case '"':
			closing = '"'
		case '“':
			closing = '”'
		}
		if closing != 0 {
			term.Quoted = true
			i++
		}
		var b strings.Builder
		for i < len(rs) {
			c := rs[i]
			if c == '\\' {
				i++
				if i == len(rs) || !strings.ContainsRune("\\\"“”-", rs[i]) {
					return nil, errors.New("无效转义")
				}
				b.WriteRune(rs[i])
				i++
				continue
			}
			if closing != 0 && c == closing {
				closing = 0
				i++
				break
			}
			if !term.Quoted {
				if unicode.IsSpace(c) {
					break
				}
				if strings.ContainsRune("\"“”", c) {
					return nil, errors.New("请用空格分隔短语")
				}
			}
			b.WriteRune(c)
			i++
		}
		if closing != 0 {
			return nil, errors.New("引号未闭合")
		}
		if i < len(rs) && !unicode.IsSpace(rs[i]) {
			return nil, errors.New("多个条件需要空格分隔")
		}
		term.Text = b.String()
		if strings.TrimSpace(term.Text) == "" || utf8.RuneCountInString(term.Text) > 64 {
			return nil, errors.New("每个条件应有 1 至 64 个字符")
		}
		terms = append(terms, term)
		if len(terms) > 8 {
			return nil, errors.New("最多支持 8 个条件")
		}
		positive = positive || !term.Negative
	}
	if !positive {
		return nil, errors.New("至少需要一个正向条件")
	}
	return terms, nil
}

type Object = map[string]any

// Compile produces the full DSL body, including optional inline filters.
func Compile(s string) (Object, error) {
	return (Request{Mode: "advanced", Size: 10, Search: s}).Plan()
}
