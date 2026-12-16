package editor

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// tokenClass groups lexer tokens into the few colours the editor uses.
type tokenClass int

const (
	classPlain tokenClass = iota
	classKeyword
	classType
	classFunction
	classString
	classNumber
	classComment
)

// span is a run of same-coloured text on one line. Col counts runes.
type span struct {
	row, col int
	text     string
	class    tokenClass
}

func classify(t chroma.TokenType) tokenClass {
	switch {
	case t.InCategory(chroma.Comment):
		return classComment
	case t == chroma.KeywordType, t == chroma.NameClass, t == chroma.NameBuiltin, t == chroma.NameException:
		return classType
	case t.InCategory(chroma.Keyword), t == chroma.OperatorWord:
		return classKeyword
	case t == chroma.NameFunction, t == chroma.NameDecorator:
		return classFunction
	case t.InSubCategory(chroma.LiteralString):
		return classString
	case t.InSubCategory(chroma.LiteralNumber):
		return classNumber
	}
	return classPlain
}

// highlight splits src into coloured spans. lang is a chroma lexer name; an
// unknown language yields plain text.
func highlight(src, lang string) []span {
	var tokens []chroma.Token
	if lexer := lexers.Get(lang); lexer != nil {
		// EnsureNL is off so that the spans add up to exactly the source.
		if it, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, src); err == nil {
			tokens = it.Tokens()
		}
	}
	if tokens == nil {
		tokens = []chroma.Token{{Type: chroma.Text, Value: src}}
	}

	var out []span
	row, col := 0, 0
	for _, t := range tokens {
		class := classify(t.Type)
		for i, part := range strings.Split(t.Value, "\n") {
			if i > 0 {
				row++
				col = 0
			}
			if part == "" {
				continue
			}
			n := len([]rune(part))
			blank := strings.TrimSpace(part) == ""
			if last := len(out) - 1; last >= 0 && out[last].row == row && (blank || out[last].class == class) {
				out[last].text += part // spaces have no colour, so they can join any span
			} else if !blank {
				out = append(out, span{row: row, col: col, text: part, class: class})
			}
			col += n
		}
	}
	return out
}
