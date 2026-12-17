package emitter

import (
	"bytes"
	"strconv"
	"strings"
)

func cWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}
func cLetter(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func cSpace(c byte) bool  { return c == ' ' || c >= '\t' && c <= '\r' && c != '\v' }

// skipCToken returns the end of a string literal or comment that starts at i,
// or i if none does. One without an end is ordinary text.
func skipCToken(s string, i int) int {
	switch {
	case s[i] == '"':
		for j := i + 1; j < len(s); j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == '"' {
				return j + 1
			}
		}
	case s[i] == '/' && i+1 < len(s) && s[i+1] == '*':
		if end := strings.Index(s[i+2:], "*/"); end >= 0 {
			return i + 2 + end + 2
		}
	case s[i] == '/' && i+1 < len(s) && s[i+1] == '/':
		if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
			return i + end
		}
		return len(s)
	}
	return i
}

// endsRegionBlock reports whether the last line leaves the block.
func endsRegionBlock(body string) bool {
	end := len(body)
	for end > 0 && cSpace(body[end-1]) {
		end--
	}
	return compactRegionExit.MatchString(body[strings.LastIndexByte(body[:end], '\n')+1:])
}

// hasSpecialLine reports C that only means the same where it stands. The
// static records of call sites and shared blocks may move along.
func hasSpecialLine(body string) bool {
	if strings.IndexByte(body, '#') < 0 && !strings.Contains(body, "static") && !strings.Contains(body, "__") {
		return false
	}
	for line := range strings.Lines(body) {
		if strings.IndexByte(line, '#') < 0 && !strings.Contains(line, "static") && !strings.Contains(line, "__") {
			continue
		}
		if !compactStatic.MatchString(line) && compactSpecial.MatchString(line) {
			return true
		}
	}
	return false
}

// localsDefined reports whether code outside of strings and comments only uses
// owner locals that it defines, and only jumps to plain labels. The activation
// inputs are the only locals of the owner in scope in a shared helper.
func localsDefined(body string) bool {
	var used [32]string
	uses, defined := used[:0], make([]string, 0, 8)
	arrow := false // the last thing but spaces was ->
	for i := 0; i < len(body); {
		c := body[i]
		if c == '"' || c == '/' {
			if end := skipCToken(body, i); end != i {
				i, arrow = end, false
				continue
			}
		}
		if !cWord(c) {
			if c == '>' && i > 0 && body[i-1] == '-' {
				arrow = true
			} else if !cSpace(c) {
				arrow = false
			}
			i++
			continue
		}
		start := i
		for i < len(body) && cWord(body[i]) {
			i++
		}
		word, field := body[start:i], arrow
		arrow = false
		switch {
		case word == "goto":
			j := i + 1
			if i < len(body) && body[i] == ' ' && j < len(body) && cLetter(body[j]) {
				for j < len(body) && cWord(body[j]) {
					j++
				}
				if j < len(body) && body[j] == ';' {
					continue
				}
			}
			return false
		case word[0] == '_' && len(word) > 1 && word[1] != '_' && cLetter(word[1]):
			if !field && word != "_entry_s" && word != "_hrv" {
				uses = append(uses, word)
			}
		case cTypeWord(word):
			j := i
			for j < len(body) && cSpace(body[j]) {
				j++
			}
			if j == i {
				continue
			}
			for j < len(body) && body[j] == '*' {
				j++
			}
			for j < len(body) && cSpace(body[j]) {
				j++
			}
			if j+1 < len(body) && body[j] == '_' && body[j+1] != '_' && cLetter(body[j+1]) {
				end := j
				for end < len(body) && cWord(body[end]) {
					end++
				}
				defined = append(defined, body[j:end])
			}
		}
	}
next:
	for _, name := range uses {
		for _, d := range defined {
			if d == name {
				continue next
			}
		}
		return false
	}
	return true
}

func cTypeWord(word string) bool {
	switch word {
	case "uint8", "uint16", "uint32", "int", "unsigned", "bool", "RecompReturn", "CpuReturnScope", "SrCompactCallSite":
		return true
	}
	return len(word) > len("sr_compact_args_") && strings.HasPrefix(word, "sr_compact_args_")
}

// calledNames calls known for each name directly in front of an opening
// parenthesis, until it returns false.
func calledNames(body string, known func(name string) bool) bool {
	for i := 0; ; i++ {
		at := strings.IndexByte(body[i:], '(')
		if at < 0 {
			return true
		}
		i += at
		start := i
		for start > 0 && cWord(body[start-1]) {
			start--
		}
		if start < i && cLetter(body[start]) && !known(body[start:i]) {
			return false
		}
	}
}

// canonicalCompactRegionBlock brings equal blocks of different owners into the
// same form: labels by their alias, temporaries by the order of their first
// use, the name of the owner as a parameter, and no comments or empty lines.
func canonicalCompactRegionBlock(body, owner string, labels map[string]string) string {
	var names []string
	text := make([]byte, 0, len(body)+32)
	for i := 0; i < len(body); {
		c := body[i]
		if c == '"' || c == '/' {
			if end := skipCToken(body, i); end != i {
				token := body[i:end]
				i = end
				if c == '/' {
					continue
				}
				if token == owner {
					token = "owner_name"
				}
				text = append(text, token...)
				continue
			}
		}
		if !cWord(c) {
			text = append(text, c)
			i++
			continue
		}
		start := i
		for i < len(body) && cWord(body[i]) {
			i++
		}
		word := body[start:i]
		if label := labels[word]; label != "" {
			word = label
		} else if compactTemporary(word) {
			n := 0
			for n < len(names) && names[n] != word {
				n++
			}
			if n == len(names) {
				names = append(names, word)
			}
			word = "_local" + strconv.Itoa(n)
		}
		text = append(text, word...)
	}
	// Spaces at the end of a line go, and so does a line of nothing else.
	text = append(text, '\n')
	kept := 0
	for line := range bytes.Lines(text) {
		line = bytes.TrimRight(line[:len(line)-1], " \t")
		if len(bytes.TrimSpace(line)) != 0 {
			kept += copy(text[kept:], line)
			text[kept] = '\n'
			kept++
		}
	}
	return string(text[:kept])
}

// compactTemporary matches _v12, _t3 and _tc4_5.
func compactTemporary(word string) bool {
	digits := func(s string) bool {
		for i := range len(s) {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return s != ""
	}
	if len(word) < 3 || word[0] != '_' {
		return false
	}
	if word[1] == 'v' || word[1] == 't' {
		if digits(word[2:]) {
			return true
		}
		if rest, ok := strings.CutPrefix(word, "_tc"); ok {
			a, b, found := strings.Cut(rest, "_")
			return found && digits(a) && digits(b)
		}
	}
	return false
}
