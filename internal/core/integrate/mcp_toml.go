package integrate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A TOML settings file (Codex's config.toml) is edited as lines: hopsesh's entry is one
// table, [servers.name], with the tables under it ([servers.name.env], and the ones the
// agent adds for its tools). Nothing is re-serialised, so comments and layout elsewhere
// stay as they were. An entry written another way (an inline table, dotted keys) is read
// but not edited: errTOMLLayout.

var errTOMLLayout = errors.New("the entry is not written as its own table; edit it by hand")

// tomlTable is a table header and the lines that follow it up to the next header.
type tomlTable struct {
	keys       []string
	start, end int // lines: the header, and one past the last line
}

var tomlBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// tomlHeaderKeys parses a table header line ("[a.b]", "[[a.b]]", `[a."b c"]`) into its keys.
func tomlHeaderKeys(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "["), "[")
	var keys []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, false
		}
		var key string
		switch s[0] {
		case '"':
			end := 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(s) {
				return nil, false
			}
			// Escapes in a quoted key are rare; a key that has one is not compared.
			if strings.Contains(s[1:end], `\`) {
				return nil, false
			}
			key, s = s[1:end], s[end+1:]
		case '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, false
			}
			key, s = s[1:1+end], s[end+2:]
		default:
			end := strings.IndexAny(s, ".] \t")
			if end <= 0 {
				return nil, false
			}
			key, s = s[:end], s[end:]
		}
		keys = append(keys, key)
		s = strings.TrimLeft(s, " \t")
		if strings.HasPrefix(s, ".") {
			s = s[1:]
			continue
		}
		if !strings.HasPrefix(s, "]") {
			return nil, false
		}
		// Only a comment may follow the header on its line.
		s = strings.TrimSpace(strings.TrimLeft(s, "]"))
		return keys, s == "" || strings.HasPrefix(s, "#")
	}
}

// tomlTables finds the table headers in lines. Lines inside a multi-line string are not
// headers.
func tomlTables(lines []string) []tomlTable {
	var out []tomlTable
	inString := ""
	for i, line := range lines {
		if inString == "" {
			if keys, ok := tomlHeaderKeys(line); ok {
				if n := len(out); n > 0 {
					out[n-1].end = i
				}
				out = append(out, tomlTable{keys: keys, start: i, end: len(lines)})
				continue
			}
		}
		for _, q := range []string{`"""`, `'''`} {
			if inString != "" && inString != q {
				continue
			}
			if strings.Count(line, q)%2 == 1 {
				if inString == "" {
					inString = q
				} else {
					inString = ""
				}
			}
		}
	}
	return out
}

func hasPrefix(keys, prefix []string) bool {
	if len(keys) < len(prefix) {
		return false
	}
	for i := range prefix {
		if keys[i] != prefix[i] {
			return false
		}
	}
	return true
}

// tomlString is s as a basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = tomlString(x)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func tomlKey(k string) string {
	if tomlBareKey.MatchString(k) {
		return k
	}
	return tomlString(k)
}

func tomlHeader(keys []string) string {
	q := make([]string, len(keys))
	for i, k := range keys {
		q[i] = tomlKey(k)
	}
	return "[" + strings.Join(q, ".") + "]"
}

// tomlLines splits a document into lines without their ends, and reports the line end
// it uses and whether the last line is ended.
func tomlLines(doc []byte) (lines []string, newline string, ended bool) {
	newline = "\n"
	s := string(doc)
	if strings.Contains(s, "\r\n") {
		newline = "\r\n"
	}
	if s == "" {
		return nil, newline, true
	}
	ended = strings.HasSuffix(s, "\n")
	lines = strings.Split(strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines, newline, ended
}

func tomlJoin(lines []string, newline string) []byte {
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, newline) + newline)
}

func blank(line string) bool { return strings.TrimSpace(line) == "" }

func blankOrComment(line string) bool {
	s := strings.TrimSpace(line)
	return s == "" || strings.HasPrefix(s, "#")
}

// tomlAppend adds the table path with the members (key, rendered value) at the end.
func tomlAppend(doc []byte, path []string, members [][2]string) []byte {
	lines, newline, _ := tomlLines(doc)
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, tomlHeader(path))
	for _, m := range members {
		lines = append(lines, tomlKey(m[0])+" = "+m[1])
	}
	return tomlJoin(lines, newline)
}

// tomlSetMembers sets the members in the table path, which must be there as a table of
// its own: a member's line is replaced, a missing one is added under the header. Every
// other line of the table stays.
func tomlSetMembers(doc []byte, path []string, members [][2]string) ([]byte, error) {
	lines, newline, _ := tomlLines(doc)
	var tab *tomlTable
	for _, t := range tomlTables(lines) {
		if len(t.keys) == len(path) && hasPrefix(t.keys, path) {
			tab = &t
			break
		}
	}
	if tab == nil {
		return nil, errTOMLLayout
	}
	var add []string
	for _, m := range members {
		line := tomlKey(m[0]) + " = " + m[1]
		is := regexp.MustCompile(`^\s*(?:` + regexp.QuoteMeta(m[0]) + `|"` + regexp.QuoteMeta(m[0]) + `"|'` + regexp.QuoteMeta(m[0]) + `')\s*=`)
		found := false
		for i := tab.start + 1; i < tab.end; i++ {
			if is.MatchString(lines[i]) {
				lines[i], found = line, true
				break
			}
		}
		if !found {
			add = append(add, line)
		}
	}
	out := append([]string{}, lines[:tab.start+1]...)
	out = append(out, add...)
	out = append(out, lines[tab.start+1:]...)
	return tomlJoin(out, newline), nil
}

// tomlRemove removes the table path and the tables under it. A comment that leads the
// next table stays with that table.
func tomlRemove(doc []byte, path []string) ([]byte, bool) {
	lines, newline, _ := tomlLines(doc)
	drop := make([]bool, len(lines))
	found := false
	for _, t := range tomlTables(lines) {
		if !hasPrefix(t.keys, path) {
			continue
		}
		found = true
		end := t.end
		if end < len(lines) {
			for end > t.start+1 && blankOrComment(lines[end-1]) {
				end--
			}
		}
		for i := t.start; i < end; i++ {
			drop[i] = true
		}
		// The blank lines that set the table apart go with it: the ones after it, or at
		// the end of the file the ones before it.
		if t.end < len(lines) {
			for i := end; i < t.end && blank(lines[i]); i++ {
				drop[i] = true
			}
		} else {
			for i := t.start - 1; i >= 0 && blank(lines[i]); i-- {
				drop[i] = true
			}
		}
	}
	if !found {
		return doc, false
	}
	var out []string
	for i, line := range lines {
		if !drop[i] {
			out = append(out, line)
		}
	}
	return tomlJoin(out, newline), true
}

// tomlHasTable reports whether a table header at or under prefix is in the document.
func tomlHasTable(doc []byte, prefix []string) bool {
	lines, _, _ := tomlLines(doc)
	for _, t := range tomlTables(lines) {
		if hasPrefix(t.keys, prefix) {
			return true
		}
	}
	return false
}
