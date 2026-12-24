package integrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// A settings file an agent shares with the user (Claude Code's .claude.json holds every
// project's state) is edited as text: only the bytes of the one member change, so key
// order, number spelling and layout elsewhere stay exactly as they were. The functions
// here work on a document json.Valid accepts.

// jsonMember is one member of an object: its key and the spans of key and value.
type jsonMember struct {
	key              string
	keyStart         int
	valStart, valEnd int
}

func jsonSkipSpace(doc []byte, i int) int {
	for i < len(doc) && (doc[i] == ' ' || doc[i] == '\t' || doc[i] == '\n' || doc[i] == '\r') {
		i++
	}
	return i
}

// jsonSkipString returns the offset after the string that starts at i.
func jsonSkipString(doc []byte, i int) int {
	for i++; i < len(doc); i++ {
		switch doc[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(doc)
}

// jsonSkipValue returns the offset after the value that starts at i.
func jsonSkipValue(doc []byte, i int) int {
	if i >= len(doc) {
		return i
	}
	switch doc[i] {
	case '"':
		return jsonSkipString(doc, i)
	case '{', '[':
		for depth := 0; i < len(doc); i++ {
			switch doc[i] {
			case '"':
				i = jsonSkipString(doc, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return i + 1
				}
			}
		}
		return len(doc)
	}
	for i < len(doc) && !strings.ContainsRune(",]} \t\r\n", rune(doc[i])) {
		i++
	}
	return i
}

// jsonMembers lists the members of the object that opens at open, and the offset of its
// closing brace.
func jsonMembers(doc []byte, open int) (members []jsonMember, end int, err error) {
	if open >= len(doc) || doc[open] != '{' {
		return nil, 0, errors.New("not a JSON object")
	}
	i := jsonSkipSpace(doc, open+1)
	for i < len(doc) && doc[i] != '}' {
		if doc[i] != '"' {
			return nil, 0, errors.New("not a JSON object")
		}
		m := jsonMember{keyStart: i}
		keyEnd := jsonSkipString(doc, i)
		if err := json.Unmarshal(doc[i:keyEnd], &m.key); err != nil {
			return nil, 0, err
		}
		i = jsonSkipSpace(doc, keyEnd)
		if i >= len(doc) || doc[i] != ':' {
			return nil, 0, errors.New("not a JSON object")
		}
		m.valStart = jsonSkipSpace(doc, i+1)
		m.valEnd = jsonSkipValue(doc, m.valStart)
		members = append(members, m)
		i = jsonSkipSpace(doc, m.valEnd)
		if i < len(doc) && doc[i] == ',' {
			i = jsonSkipSpace(doc, i+1)
		}
	}
	if i >= len(doc) {
		return nil, 0, errors.New("not a JSON object")
	}
	return members, i, nil
}

// jsonFind is the member a parser would use for key: the last one with that name.
func jsonFind(members []jsonMember, key string) int {
	for i := len(members) - 1; i >= 0; i-- {
		if members[i].key == key {
			return i
		}
	}
	return -1
}

// jsonStyle is how the document is laid out, so that what hopsesh adds looks like the rest.
type jsonStyle struct {
	compact bool   // one line, no spaces
	indent  string // one level
	newline string
}

func jsonStyleOf(doc []byte) jsonStyle {
	st := jsonStyle{indent: "  ", newline: "\n"}
	body := bytes.TrimSpace(doc)
	if !bytes.ContainsRune(body, '\n') {
		st.compact = len(body) > 2 // "{}" has no layout to follow
		return st
	}
	if bytes.Contains(doc, []byte("\r\n")) {
		st.newline = "\r\n"
	}
	// The first member's indentation is one level.
	if i := bytes.IndexByte(doc, '\n'); i >= 0 {
		j := i + 1
		for j < len(doc) && (doc[j] == ' ' || doc[j] == '\t') {
			j++
		}
		if j > i+1 && j < len(doc) && doc[j] == '"' {
			st.indent = string(doc[i+1 : j])
		}
	}
	return st
}

// format lays val out as a member value at depth levels of indentation.
func (st jsonStyle) format(val []byte, depth int) ([]byte, error) {
	var buf bytes.Buffer
	if st.compact {
		if err := json.Compact(&buf, val); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	if err := json.Indent(&buf, val, strings.Repeat(st.indent, depth), st.indent); err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(buf.Bytes(), []byte("\n"), []byte(st.newline)), nil
}

func jsonQuote(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // paths keep & < > as they are
	_ = enc.Encode(s)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func splice(doc []byte, from, to int, with []byte) []byte {
	out := make([]byte, 0, len(doc)-(to-from)+len(with))
	out = append(out, doc[:from]...)
	out = append(out, with...)
	return append(out, doc[to:]...)
}

// jsonSet sets the member at path (keys from the top object) to val, creating the
// objects on the way that are missing. Only that member's bytes change.
func jsonSet(doc []byte, path []string, val []byte) ([]byte, error) {
	if len(bytes.TrimSpace(doc)) == 0 {
		doc = []byte("{}\n")
	}
	st := jsonStyleOf(doc)
	pos := jsonSkipSpace(doc, 0)
	for depth, key := range path {
		members, end, err := jsonMembers(doc, pos)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.Join(path[:depth], "."), err)
		}
		at := jsonFind(members, key)
		if at >= 0 && depth < len(path)-1 {
			pos = members[at].valStart
			continue
		}
		if at >= 0 {
			v, err := st.format(val, depth+1)
			if err != nil {
				return nil, err
			}
			return splice(doc, members[at].valStart, members[at].valEnd, v), nil
		}
		// Not there: add the member, with the rest of the path as objects inside it.
		v := val
		for i := len(path) - 1; i > depth; i-- {
			v = bytes.Join([][]byte{[]byte("{"), jsonQuote(path[i]), []byte(":"), v, []byte("}")}, nil)
		}
		if v, err = st.format(v, depth+1); err != nil {
			return nil, err
		}
		sep, in, out := ": ", st.newline+strings.Repeat(st.indent, depth+1), st.newline+strings.Repeat(st.indent, depth)
		if st.compact {
			sep, in, out = ":", "", ""
		}
		member := append(append(append([]byte(in), jsonQuote(key)...), sep...), v...)
		if len(members) == 0 {
			return splice(doc, pos+1, end, append(member, out...)), nil
		}
		last := members[len(members)-1].valEnd
		return splice(doc, last, last, append([]byte(","), member...)), nil
	}
	return nil, errors.New("no key to set")
}

// jsonDelete removes the member at path, with its comma. It reports whether there was one.
func jsonDelete(doc []byte, path []string) ([]byte, bool, error) {
	if len(bytes.TrimSpace(doc)) == 0 || len(path) == 0 {
		return doc, false, nil
	}
	pos := jsonSkipSpace(doc, 0)
	for depth, key := range path {
		if pos >= len(doc) || doc[pos] != '{' {
			return doc, false, nil // the table is not an object: nothing of ours in it
		}
		members, end, err := jsonMembers(doc, pos)
		if err != nil {
			return nil, false, err
		}
		at := jsonFind(members, key)
		if at < 0 {
			return doc, false, nil
		}
		if depth < len(path)-1 {
			pos = members[at].valStart
			continue
		}
		switch {
		case at+1 < len(members):
			return splice(doc, members[at].keyStart, members[at+1].keyStart, nil), true, nil
		case at > 0:
			return splice(doc, members[at-1].valEnd, members[at].valEnd, nil), true, nil
		}
		return splice(doc, pos+1, end, nil), true, nil
	}
	return doc, false, nil
}
