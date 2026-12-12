package config

import "strings"

// A command that acts asks whether a term is the name; a command that reads asks whether it starts one of its words.

// SameName takes a name as typed, never part of one. Only case is ignored, so two spellings are two names.
func SameName(name, term string) bool {
	return term != "" && strings.EqualFold(name, term)
}

// WordStartsWith reports whether term starts a word of name, words being split by anything not a letter or digit: "go"
// finds "go-task" and never "cargo". The term keeps its own separators, so "studio" does not find "lmstudio".
func WordStartsWith(name, term string) bool {
	n, t := strings.ToLower(name), strings.ToLower(term)
	if t == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(n[from:], t)
		if i < 0 {
			return false
		}
		at := from + i
		if at == 0 || !isWordByte(n[at-1]) {
			return true
		}
		from = at + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}
