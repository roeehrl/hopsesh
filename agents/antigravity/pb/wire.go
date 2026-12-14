// Package pb reads, writes and rewrites Antigravity's protobuf messages at the wire level,
// with a partial schema hopsesh keeps itself: the field numbers it reads and rewrites
// (decision D2). Google's own descriptors are never shipped. A field the schema does not
// know is kept byte for byte, so a message decoded and encoded again without a change is
// the same bytes.
package pb

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// ErrFormat is data that is not the protobuf hopsesh reads: bytes that do not parse as a
// message, or a field the schema knows with another wire type than it knows it by.
var ErrFormat = errors.New("not the Antigravity format hopsesh reads")

// Field is one field of a message, as it was encoded.
type Field struct {
	Num  protowire.Number
	Type protowire.Type
	// Tag and Value are the field's bytes as they were encoded: its tag, and its value (a
	// length-delimited field's with its length, a group's fields with its end tag).
	Tag, Value []byte
}

// Message is a message's fields, in their order on the wire.
type Message []Field

// Decode splits b into its fields. Bytes that do not parse as a message are ErrFormat.
func Decode(b []byte) (Message, error) {
	var m Message
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, fmt.Errorf("%w: %v", ErrFormat, protowire.ParseError(n))
		}
		v := protowire.ConsumeFieldValue(num, typ, b[n:])
		if v < 0 {
			return nil, fmt.Errorf("%w: field %d: %v", ErrFormat, num, protowire.ParseError(v))
		}
		m = append(m, Field{Num: num, Type: typ, Tag: b[:n:n], Value: b[n : n+v : n+v]})
		b = b[n+v:]
	}
	return m, nil
}

// Encode is the message's bytes: each field's tag and value as they were, or as they
// were set.
func (m Message) Encode() []byte {
	n := 0
	for _, f := range m {
		n += len(f.Tag) + len(f.Value)
	}
	out := make([]byte, 0, n)
	for _, f := range m {
		out = append(out, f.Tag...)
		out = append(out, f.Value...)
	}
	return out
}

// All are the fields numbered num, in order (a repeated field's elements).
func (m Message) All(num protowire.Number) []Field {
	var out []Field
	for _, f := range m {
		if f.Num == num {
			out = append(out, f)
		}
	}
	return out
}

// Last is the last field numbered num: the one that counts for a field that is not
// repeated.
func (m Message) Last(num protowire.Number) (Field, bool) {
	for i := len(m) - 1; i >= 0; i-- {
		if m[i].Num == num {
			return m[i], true
		}
	}
	return Field{}, false
}

// Bytes is a length-delimited field's content (nil for another wire type).
func (f Field) Bytes() []byte {
	if f.Type != protowire.BytesType {
		return nil
	}
	b, n := protowire.ConsumeBytes(f.Value)
	if n < 0 {
		return nil
	}
	return b
}

// Uint is a varint or fixed field's value (0 for another wire type).
func (f Field) Uint() uint64 {
	var (
		v uint64
		n int
	)
	switch f.Type {
	case protowire.VarintType:
		v, n = protowire.ConsumeVarint(f.Value)
	case protowire.Fixed32Type:
		var w uint32
		w, n = protowire.ConsumeFixed32(f.Value)
		v = uint64(w)
	case protowire.Fixed64Type:
		v, n = protowire.ConsumeFixed64(f.Value)
	default:
		return 0
	}
	if n < 0 {
		return 0
	}
	return v
}

// SetBytes replaces a length-delimited field's content; its tag stays as it was.
func (f *Field) SetBytes(b []byte) {
	f.Value = protowire.AppendBytes(nil, b)
}

// Builder encodes a new message, field by field, in the order they are added.
type Builder struct{ b []byte }

// Varint adds an integer, bool or enum field.
func (b *Builder) Varint(num protowire.Number, v uint64) *Builder {
	b.b = protowire.AppendTag(b.b, num, protowire.VarintType)
	b.b = protowire.AppendVarint(b.b, v)
	return b
}

// String adds a text field.
func (b *Builder) String(num protowire.Number, s string) *Builder {
	return b.Raw(num, []byte(s))
}

// Raw adds a length-delimited field: bytes, or an encoded message.
func (b *Builder) Raw(num protowire.Number, v []byte) *Builder {
	b.b = protowire.AppendTag(b.b, num, protowire.BytesType)
	b.b = protowire.AppendBytes(b.b, v)
	return b
}

// Message adds a message field.
func (b *Builder) Message(num protowire.Number, m *Builder) *Builder {
	var v []byte
	if m != nil {
		v = m.b
	}
	return b.Raw(num, v)
}

// Encode is the message's bytes.
func (b *Builder) Encode() []byte { return append([]byte(nil), b.b...) }

// FieldBytes is the content of a message's field num as the message holds it (its last
// occurrence); ok is false when b has none or does not parse.
func FieldBytes(b []byte, num protowire.Number) ([]byte, bool) {
	m, err := Decode(b)
	if err != nil {
		return nil, false
	}
	f, ok := m.Last(num)
	if !ok || f.Type != protowire.BytesType {
		return nil, false
	}
	return f.Bytes(), true
}

// SetBytes sets a length-delimited field of an encoded message: every occurrence of num
// gets v (a field that is not repeated keeps its place), or, when there is none, it is
// added at the end.
func SetBytes(b []byte, num protowire.Number, v []byte) ([]byte, error) {
	m, err := Decode(b)
	if err != nil {
		return nil, err
	}
	found := false
	for i := range m {
		if m[i].Num != num {
			continue
		}
		if m[i].Type != protowire.BytesType {
			return nil, fmt.Errorf("%w: field %d is wire type %d", ErrFormat, num, m[i].Type)
		}
		m[i].SetBytes(v)
		found = true
	}
	if !found {
		return append(m.Encode(), new(Builder).Raw(num, v).Encode()...), nil
	}
	return m.Encode(), nil
}
