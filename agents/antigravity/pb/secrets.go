package pb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// Secrets hands every piece of text in b that holds a likely secret (has) to fix, once,
// and re-encodes the length of every field fix changed. b is an encoded message of the
// schema's message name; "" is a message the schema does not know (every field unknown).
// at names b in errors.
//
// A field the schema knows is text as what it is (a JSON field's text whole, as JSON);
// a message field is read field by field. A field it does not know is read as a message
// when its bytes parse as one and a field of that holds the secret, else as text when
// they are UTF-8. Bytes that are neither, an opaque field (a signature) and a group are
// handed to fix too, as bytes, but must come back as they are: one fix changes (a
// redaction) fails the call, naming the field, so a secret is never left unredacted
// silently. So does a changed text that still holds one, or a JSON field fix leaves as
// invalid JSON.
func Secrets(b []byte, name, at string, has func([]byte) bool, fix func(string) string) ([]byte, error) {
	var ms *MessageSpec
	if name != "" {
		if ms = schema[name]; ms == nil {
			return nil, fmt.Errorf("pb: the schema has no message %s", name)
		}
	}
	if !has(b) {
		return b, nil
	}
	if _, err := Decode(b); err != nil {
		return nil, fmt.Errorf("%s: %w", at, err)
	}
	out, err := secrets{has: has, fix: fix}.message(b, ms, at)
	if err != nil || bytes.Equal(out, b) {
		return out, err
	}
	// Redacted: read the result again, the same way; a piece of text that still holds a
	// secret fails it.
	_, err = secrets{has: has, fix: func(t string) string {
		return "\x00" + t // any change fails the field, naming it
	}}.message(out, ms, at)
	if err != nil {
		return nil, fmt.Errorf("pb: a likely secret is left after redaction: %w", err)
	}
	return out, nil
}

type secrets struct {
	has func([]byte) bool
	fix func(string) string
}

func (s secrets) message(b []byte, ms *MessageSpec, path string) ([]byte, error) {
	if !s.has(b) {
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
		if fd.Type == protowire.StartGroupType {
			if s.has(fd.Value) {
				if err := s.keep(fd.Value, at); err != nil {
					return nil, err
				}
			}
			continue
		}
		v := fd.Bytes()
		if fd.Type != protowire.BytesType || !s.has(v) {
			continue
		}
		var nv []byte
		switch {
		case known && (fs.Kind == Opaque || fs.Kind == Varint || fs.Kind == Fixed32):
			if err := s.keep(v, at); err != nil {
				return nil, err
			}
			continue
		case known && (fs.Kind == String || fs.Kind == JSON):
			if nv, err = s.text(v, fs.Kind == JSON, at); err != nil {
				return nil, err
			}
		case known && fs.Kind == Msg:
			if nv, err = s.message(v, schema[fs.Of], at); err != nil {
				return nil, err
			}
		case s.inField(v):
			if nv, err = s.message(v, nil, at); err != nil {
				return nil, err
			}
		case utf8.Valid(v):
			if nv, err = s.text(v, false, at); err != nil {
				return nil, err
			}
		default:
			if err := s.keep(v, at); err != nil {
				return nil, err
			}
			continue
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

// text fixes one text field.
func (s secrets) text(v []byte, isJSON bool, at string) ([]byte, error) {
	out := s.fix(string(v))
	if out == string(v) {
		return v, nil
	}
	if s.has([]byte(out)) {
		return nil, fmt.Errorf("pb: %s still holds a likely secret after redaction", at)
	}
	if isJSON && json.Valid(v) && !json.Valid([]byte(out)) {
		return nil, fmt.Errorf("pb: redacting %s left it invalid JSON", at)
	}
	return []byte(out), nil
}

// keep hands bytes that cannot be rewritten to fix, which must leave them as they are.
func (s secrets) keep(v []byte, at string) error {
	if s.fix(string(v)) != string(v) {
		return fmt.Errorf("pb: %s holds a likely secret hopsesh cannot redact (not text it can read)", at)
	}
	return nil
}

// inField reports whether v, a field the schema does not know, is a message with a field
// that holds the secret: then it is read as one.
func (s secrets) inField(v []byte) bool {
	m, err := Decode(v)
	if err != nil || len(m) == 0 {
		return false
	}
	for _, fd := range m {
		if fd.Type != protowire.BytesType {
			continue
		}
		f := fd.Bytes()
		if !s.has(f) {
			continue
		}
		if s.inField(f) || utf8.Valid(f) {
			return true
		}
	}
	return false
}
