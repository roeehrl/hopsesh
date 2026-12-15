package pb

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// Rewriter maps paths in a message (Rewrite).
type Rewriter struct {
	// Old are the old paths in every form a field may hold them in: a plain absolute
	// path, its file:// URI, its JSON-escaped form. Only fields whose bytes hold one are
	// looked at, and none may be left after the rewrite.
	Old []string
	// New are the new paths in the same forms. An old form inside a new one (a folder
	// moved into itself) is the new path there, not one left over.
	New []string
	// Text maps the paths in a text field: the core's text rewriter, with the mappings.
	Text func(s string) string
	// JSON maps the paths in a text field that holds JSON (a tool call's arguments): the
	// core's JSON rewriter. Nil uses Text.
	JSON func(s string) (string, error)
}

// Rewrite maps the paths in b, an encoded message of the schema's message name, and
// re-encodes the length of every field it changed. It is guided by the old paths: only a
// length-delimited field whose bytes hold one is touched, every other byte is kept as it
// is, so b comes back unchanged when it holds none.
//
// A field the schema knows is rewritten as what it is: text with Text, JSON with JSON,
// a message field by field; opaque fields (signatures) never change. A field it does not
// know is taken for a message when its bytes parse as one and the rewrite of its fields
// leaves no old path, else for text when they are UTF-8; otherwise Rewrite fails, naming
// the field, rather than guess at bytes it cannot read. A field the schema knows that
// came with another wire type fails too (ErrFormat).
//
// Last, every text field is checked again: one that still holds an old path (on path
// boundaries) fails the rewrite, so a partial one is never written.
func Rewrite(b []byte, name string, rw Rewriter) ([]byte, error) {
	ms := schema[name]
	if ms == nil {
		return nil, fmt.Errorf("pb: the schema has no message %s", name)
	}
	if rw.Text == nil {
		return nil, errors.New("pb: a rewrite needs a text rewriter")
	}
	out, err := rw.message(b, ms, name)
	if err != nil {
		return nil, err
	}
	at, err := rw.left(out, ms, name)
	if err != nil {
		return nil, err
	}
	if at != "" {
		return nil, fmt.Errorf("pb: %s still holds an old path after the rewrite", at)
	}
	return out, nil
}

// mentions reports whether b holds an old form anywhere, boundaries or not: the cheap
// test that decides whether a field is looked at.
func (rw Rewriter) mentions(b []byte) bool {
	for _, o := range rw.Old {
		if o != "" && bytes.Contains(b, []byte(o)) {
			return true
		}
	}
	return false
}

// message rewrites the fields of one message (ms nil: a message the schema does not
// know).
func (rw Rewriter) message(b []byte, ms *MessageSpec, path string) ([]byte, error) {
	if !rw.mentions(b) {
		return b, nil
	}
	m, err := Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	changed := false
	for i := range m {
		fd := &m[i]
		fs, known := ms.field(fd.Num)
		at := path + "." + ms.name(fd.Num)
		if known && !fs.wireOK(fd.Type) {
			return nil, fmt.Errorf("%w: %s is wire type %d, not %d", ErrFormat, at, fd.Type, fs.Kind.wire())
		}
		if fd.Type == protowire.StartGroupType && rw.mentions(fd.Value) {
			return nil, fmt.Errorf("pb: %s is a group that holds an old path; hopsesh does not rewrite groups", at)
		}
		v := fd.Bytes()
		if fd.Type != protowire.BytesType || !rw.mentions(v) {
			continue
		}
		var nv []byte
		switch {
		case known && (fs.Kind == Opaque || fs.Kind == Varint || fs.Kind == Fixed32):
			continue // a signature, or packed numbers
		case known && fs.Kind == String:
			nv = []byte(rw.Text(string(v)))
		case known && fs.Kind == JSON:
			s, err := rw.json(string(v))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", at, err)
			}
			nv = []byte(s)
		case known && fs.Kind == Msg:
			if nv, err = rw.message(v, schema[fs.Of], at); err != nil {
				return nil, err
			}
		default:
			if nv, err = rw.unknown(v, at); err != nil {
				return nil, err
			}
		}
		if !bytes.Equal(nv, v) {
			fd.SetBytes(nv)
			changed = true
		}
	}
	if !changed {
		return b, nil
	}
	return m.Encode(), nil
}

// unknown rewrites a length-delimited field the schema does not know: as a message when
// it parses as one and that leaves no old path, else as text when it is UTF-8.
func (rw Rewriter) unknown(v []byte, at string) ([]byte, error) {
	if _, err := Decode(v); err == nil {
		if nv, err := rw.message(v, nil, at); err == nil {
			if left, err := rw.left(nv, nil, at); err == nil && left == "" {
				return nv, nil
			}
		}
	}
	if utf8.Valid(v) {
		return []byte(rw.Text(string(v))), nil
	}
	return nil, fmt.Errorf("pb: %s holds an old path but is neither a message nor text hopsesh can read", at)
}

func (rw Rewriter) json(s string) (string, error) {
	if rw.JSON == nil {
		return rw.Text(s), nil
	}
	return rw.JSON(s)
}

// left is the first text field at or below b that still holds an old path ("" for
// none), read the way message reads fields.
func (rw Rewriter) left(b []byte, ms *MessageSpec, path string) (string, error) {
	if !rw.mentions(b) {
		return "", nil
	}
	m, err := Decode(b)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	for _, fd := range m {
		fs, known := ms.field(fd.Num)
		at := path + "." + ms.name(fd.Num)
		if fd.Type == protowire.StartGroupType && rw.mentions(fd.Value) {
			return at, nil
		}
		v := fd.Bytes()
		if fd.Type != protowire.BytesType || !rw.mentions(v) {
			continue
		}
		switch {
		case known && (fs.Kind == Opaque || fs.Kind == Varint || fs.Kind == Fixed32):
			continue
		case known && (fs.Kind == String || fs.Kind == JSON):
			if rw.holds(string(v)) {
				return at, nil
			}
		case known && fs.Kind == Msg:
			if l, err := rw.left(v, schema[fs.Of], at); err != nil || l != "" {
				return l, err
			}
		default:
			if _, err := Decode(v); err == nil {
				if l, err := rw.left(v, nil, at); err == nil && l == "" {
					continue
				}
			}
			if !utf8.Valid(v) || rw.holds(string(v)) {
				return at, nil
			}
		}
	}
	return "", nil
}

// holds reports whether text still holds an old path on path boundaries, once the new
// paths in it are set aside.
func (rw Rewriter) holds(s string) bool {
	for _, n := range rw.New {
		if n != "" {
			s = strings.ReplaceAll(s, n, "\x00")
		}
	}
	for _, o := range rw.Old {
		if o == "" {
			continue
		}
		for i := 0; ; {
			j := strings.Index(s[i:], o)
			if j < 0 {
				break
			}
			start, end := i+j, i+j+len(o)
			if (start == 0 || !segmentByte(s[start-1])) && (end == len(s) || !segmentByte(s[end])) {
				return true
			}
			i = start + 1
		}
	}
	return false
}

// segmentByte reports whether c continues a path segment's name (as the core's rewriter
// reads one).
func segmentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c >= 0x80
}

// RewriteUnknown is Rewrite for a message the schema does not know (a conversation's
// executor_metadata, parent_references and battle_mode_infos rows, a step's render_info):
// every field is unknown, read as a message when it parses as one and as text otherwise.
// at names the message in errors.
func RewriteUnknown(b []byte, at string, rw Rewriter) ([]byte, error) {
	if rw.Text == nil {
		return nil, errors.New("pb: a rewrite needs a text rewriter")
	}
	if !rw.mentions(b) {
		return b, nil
	}
	if _, err := Decode(b); err != nil {
		return nil, fmt.Errorf("%s: %w", at, err)
	}
	out, err := rw.message(b, nil, at)
	if err != nil {
		return nil, err
	}
	left, err := rw.left(out, nil, at)
	if err != nil {
		return nil, err
	}
	if left != "" {
		return nil, fmt.Errorf("pb: %s still holds an old path after the rewrite", left)
	}
	return out, nil
}
