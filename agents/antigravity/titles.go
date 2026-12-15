package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A conversation's title, as the person set it, is in its annotation,
// annotations/<id>.pbtxt: a text-format proto with a top-level title field beside its tags
// and its archived and pinned state. agy's lists take it before the title Antigravity made.

// maxAnnotation is the largest annotation the module reads.
const maxAnnotation = 1 << 20

// annotationInfos are a store's annotations, by conversation id.
func annotationInfos(h agent.Host, s store) map[string]fs.FileInfo {
	infos, err := h.FS().ReadDir(h.Path().Join(s.Dir, "annotations"))
	if err != nil {
		return nil
	}
	out := map[string]fs.FileInfo{}
	for _, fi := range infos {
		if sid, ok := strings.CutSuffix(fi.Name(), ".pbtxt"); ok && idRE.MatchString(sid) && fi.Mode().IsRegular() {
			out[sid] = fi
		}
	}
	return out
}

// readAnnotation is a conversation's title from its annotation ("" when it has none). An
// annotation not in infos is not read.
func readAnnotation(h agent.Host, s store, sid string, infos map[string]fs.FileInfo) string {
	if infos[sid] == nil {
		return ""
	}
	b, err := h.FS().ReadFile(s.annotation(h, sid), maxAnnotation)
	if err != nil {
		return ""
	}
	t, _, _, _ := annotationTitle(b)
	return strings.TrimSpace(t)
}

// annotationTitle finds the top-level title field of a text-format proto: its value, and
// the span of the field to replace. The last one counts, as a proto parser reads it. ok
// is false when there is none; err is text that does not read as a text proto.
func annotationTitle(b []byte) (title string, start, end int, err error) {
	start, end = -1, -1
	depth := 0
	i := 0
	for i < len(b) {
		c := b[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || c == ';' || c == ':':
			i++
		case c == '#':
			for i < len(b) && b[i] != '\n' {
				i++
			}
		case c == '{' || c == '<' || c == '[':
			depth++
			i++
		case c == '}' || c == '>' || c == ']':
			depth--
			i++
		case c == '"' || c == '\'':
			_, n, e := textString(b[i:])
			if e != nil {
				return "", -1, -1, e
			}
			i += n
		default:
			j := i
			for j < len(b) && isIdent(b[j]) {
				j++
			}
			if j == i {
				return "", -1, -1, fmt.Errorf("unexpected %q in the annotation", c)
			}
			if depth == 0 && string(b[i:j]) == "title" {
				if v, n, ok := titleValue(b[j:]); ok {
					title, start, end = v, i, j+n
					i = j + n
					continue
				}
			}
			i = j
		}
	}
	return title, start, end, nil
}

// titleValue reads a field's value after its name: an optional colon, then one or more
// adjacent strings, which concatenate. n is how far it read.
func titleValue(b []byte) (v string, n int, ok bool) {
	i := 0
	skip := func() {
		for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
			i++
		}
	}
	skip()
	if i < len(b) && b[i] == ':' {
		i++
	}
	var sb strings.Builder
	for {
		skip()
		if i >= len(b) || (b[i] != '"' && b[i] != '\'') {
			break
		}
		s, m, err := textString(b[i:])
		if err != nil {
			return "", 0, false
		}
		sb.WriteString(s)
		i += m
		n, ok = i, true
	}
	return sb.String(), n, ok
}

// textString reads a quoted text-format string at the start of b: its value and its
// length in b.
func textString(b []byte) (string, int, error) {
	q := b[0]
	end := 1
	for ; end < len(b); end++ {
		if b[end] == '\\' {
			end++
			continue
		}
		if b[end] == q || b[end] == '\n' {
			break
		}
	}
	if end >= len(b) || b[end] != q {
		return "", 0, errors.New("a string in the annotation does not end")
	}
	s, err := unquoteText(string(b[1:end]), q)
	if err != nil {
		return "", 0, fmt.Errorf("a string in the annotation does not read: %w", err)
	}
	return s, end + 1, nil
}

// unquoteText undoes the text format's escapes in a string's body (without its quotes q).
// Both \' and \" are escapes in either kind of string, and the other quote may also appear
// bare.
func unquoteText(raw string, q byte) (string, error) {
	var sb strings.Builder
	for raw != "" {
		quote := q
		if len(raw) > 1 && raw[0] == '\\' && (raw[1] == '\'' || raw[1] == '"') {
			quote = raw[1]
		}
		r, multibyte, tail, err := strconv.UnquoteChar(raw, quote)
		if err != nil {
			return "", err
		}
		if multibyte {
			sb.WriteRune(r)
		} else {
			sb.WriteByte(byte(r))
		}
		raw = tail
	}
	return sb.String(), nil
}

func isIdent(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || c == '+'
}

// quoteText is a text-format string: UTF-8 kept as it is, quotes, backslashes and control
// characters escaped.
func quoteText(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			sb.WriteString(`\"`)
		case r == '\\':
			sb.WriteString(`\\`)
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&sb, `\%03o`, r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// withTitle is an annotation with its title set, every other field kept as it was.
func withTitle(b []byte, title string) ([]byte, error) {
	field := "title: " + quoteText(title)
	_, start, end, err := annotationTitle(b)
	if err != nil {
		return nil, err
	}
	if start >= 0 {
		return []byte(string(b[:start]) + field + string(b[end:])), nil
	}
	out := string(b)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return []byte(out + field + "\n"), nil
}

// Rename sets the conversation's title in its annotation, where agy's own rename keeps it,
// so agy and the app show it too. A conversation that is open is not renamed: the program
// that has it open keeps its annotation in memory and would write it back. Nor is one in
// a format hopsesh does not read.
func (m *Module) Rename(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, title string) error {
	t, err := agent.CheckTitle(title)
	if err != nil {
		return err
	}
	sid := s.Key.Session
	st, err := locate(h, in, sid)
	if err != nil {
		return err
	}
	if _, err := readConv(ctx, h, st.db(h, string(sid))); err != nil {
		return fmt.Errorf("%w: %w", agent.ErrUnsupported, err)
	}
	live, err := m.Live(ctx, h, in, []agent.SessionID{sid})
	if err != nil {
		return err
	}
	switch live[sid].State {
	case agent.Live:
		return fmt.Errorf("%w: close it in Antigravity to rename it", agent.ErrLive)
	case agent.Unknown:
		return fmt.Errorf("%w: hopsesh cannot tell whether Antigravity has it open", agent.ErrLive)
	}
	p := st.annotation(h, string(sid))
	b, err := h.FS().ReadFile(p, maxAnnotation)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := withTitle(b, t)
	if err != nil {
		return &agent.FormatError{Path: p, Err: err}
	}
	return h.FS().WriteFile(p, out, 0o644)
}
