package main

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
)

// A finding is one fact compared: what hopsesh knows and what the binary says.
type finding struct {
	At   string // "exa.cortex_pb.CortexStepMetadata.4 tool_call", "steps.step_format"
	Want string // hopsesh's
	Got  string // the binary's; "" when it is missing there
	// Bad is a change that breaks what hopsesh reads or writes; a renamed field or an
	// enum value's new name is only reported (Note).
	Bad  bool
	Note string
}

func (f finding) ok() bool { return !f.Bad && f.Note == "" }

// mapEntry is the partial schema's stand-in for a map<string,string> field's entries.
const mapEntry = "map<string,string>"

// compareSchema checks every message, field and enum value hopsesh's partial schema
// knows against the binary's descriptors. Every fact compared is a finding; the ones that
// changed are Bad (or carry a Note).
func compareSchema(ix *index, schema map[string]*pb.MessageSpec, enums []pb.EnumSpec) []finding {
	var out []finding
	names := make([]string, 0, len(schema))
	for n := range schema {
		if n != mapEntry {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		ms := schema[name]
		m := ix.message(name)
		if m == nil {
			out = append(out, finding{At: name, Want: "message", Bad: true, Note: "no such message in the binary"})
			continue
		}
		byNum := map[int32]*descriptorpb.FieldDescriptorProto{}
		for _, f := range m.GetField() {
			byNum[f.GetNumber()] = f
		}
		nums := make([]int, 0, len(ms.Fields))
		for n := range ms.Fields {
			nums = append(nums, int(n))
		}
		sort.Ints(nums)
		for _, n := range nums {
			out = append(out, compareField(ix, name, protowire.Number(n), ms.Fields[protowire.Number(n)], byNum[int32(n)]))
		}
	}
	for _, e := range enums {
		out = append(out, compareEnum(ix, e)...)
	}
	return out
}

// kindOf is what hopsesh would call a descriptor's field.
func kindOf(f *descriptorpb.FieldDescriptorProto) string {
	switch f.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_UINT32, descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32, descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_BOOL, descriptorpb.FieldDescriptorProto_TYPE_ENUM:
		return "varint"
	case descriptorpb.FieldDescriptorProto_TYPE_FLOAT, descriptorpb.FieldDescriptorProto_TYPE_FIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED32:
		return "fixed32"
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE, descriptorpb.FieldDescriptorProto_TYPE_FIXED64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return "fixed64"
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return "string"
	case descriptorpb.FieldDescriptorProto_TYPE_BYTES:
		return "bytes"
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE:
		return "message"
	case descriptorpb.FieldDescriptorProto_TYPE_GROUP:
		return "group"
	}
	return "unknown"
}

// kindName names a partial-schema kind, and says which descriptor kinds it may be.
func kindName(k pb.Kind) (string, map[string]bool) {
	switch k {
	case pb.Varint:
		return "varint", map[string]bool{"varint": true}
	case pb.Fixed32:
		return "fixed32", map[string]bool{"fixed32": true}
	case pb.String:
		return "string", map[string]bool{"string": true}
	case pb.JSON:
		return "string (JSON)", map[string]bool{"string": true}
	case pb.Opaque:
		return "string or bytes (kept as is)", map[string]bool{"string": true, "bytes": true}
	case pb.Msg:
		return "message", map[string]bool{"message": true}
	}
	return "unknown", nil
}

// describe is a partial-schema field as the report and the snapshot show it.
func describe(fs pb.FieldSpec) string {
	k, _ := kindName(fs.Kind)
	if fs.Kind == pb.Msg && fs.Of != "" {
		k += " " + fs.Of
	}
	if fs.Repeated {
		k = "repeated " + k
	}
	return fs.Name + ": " + k
}

// describeDesc is a descriptor's field in the same words.
func describeDesc(f *descriptorpb.FieldDescriptorProto) string {
	k := kindOf(f)
	if t := strings.TrimPrefix(f.GetTypeName(), "."); t != "" && k == "message" {
		k += " " + t
	} else if k == "varint" && f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM {
		k += " (enum " + strings.TrimPrefix(f.GetTypeName(), ".") + ")"
	}
	if f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		k = "repeated " + k
	}
	return f.GetName() + ": " + k
}

func compareField(ix *index, msg string, num protowire.Number, fs pb.FieldSpec, f *descriptorpb.FieldDescriptorProto) finding {
	fd := finding{At: fmt.Sprintf("%s.%d", msg, num), Want: describe(fs)}
	if f == nil {
		fd.Bad, fd.Note = true, "no field with this number in the binary (removed or reserved)"
		return fd
	}
	fd.Got = describeDesc(f)
	_, allowed := kindName(fs.Kind)
	got := kindOf(f)
	var bad []string
	if !allowed[got] {
		bad = append(bad, "its kind changed")
	}
	repeated := f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	if repeated != fs.Repeated {
		bad = append(bad, "it is "+map[bool]string{true: "repeated", false: "no longer repeated"}[repeated])
	}
	if fs.Kind == pb.Msg && got == "message" {
		t := strings.TrimPrefix(f.GetTypeName(), ".")
		switch {
		case fs.Of == mapEntry:
			if !stringMap(ix, t) {
				bad = append(bad, "it is no longer a map from string to string")
			}
		case fs.Of != "" && t != fs.Of:
			bad = append(bad, "it holds another message")
		}
	}
	if len(bad) > 0 {
		fd.Bad, fd.Note = true, strings.Join(bad, "; ")
	} else if f.GetName() != fs.Name {
		fd.Note = "renamed (the wire format is the same)"
	}
	return fd
}

// stringMap reports whether a message is a map<string,string> entry.
func stringMap(ix *index, name string) bool {
	m := ix.message(name)
	if m == nil || !m.GetOptions().GetMapEntry() {
		return false
	}
	var k, v bool
	for _, f := range m.GetField() {
		s := f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_STRING
		k = k || f.GetNumber() == 1 && s
		v = v || f.GetNumber() == 2 && s
	}
	return k && v
}

func compareEnum(ix *index, e pb.EnumSpec) []finding {
	d := ix.enums[e.Name]
	if d == nil {
		return []finding{{At: e.Name, Want: "enum", Bad: true, Note: "no such enum in the binary"}}
	}
	byName := map[string]int32{}
	byNum := map[int32]string{}
	for _, v := range d.GetValue() {
		byName[v.GetName()] = v.GetNumber()
		if _, ok := byNum[v.GetNumber()]; !ok {
			byNum[v.GetNumber()] = v.GetName()
		}
	}
	names := make([]string, 0, len(e.Values))
	for n := range e.Values {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return e.Values[names[i]] < e.Values[names[j]] })
	var out []finding
	for _, n := range names {
		want := e.Values[n]
		fd := finding{At: e.Name + "." + n, Want: fmt.Sprint(want)}
		got, ok := byName[n]
		switch {
		case ok && got == want:
			fd.Got = fmt.Sprint(got)
		case ok:
			fd.Got, fd.Bad, fd.Note = fmt.Sprint(got), true, "the value changed"
		case byNum[want] != "" && e.ByName:
			fd.Got, fd.Bad, fd.Note = fmt.Sprintf("%d (now %s)", want, byNum[want]), true, "renamed, and hopsesh reads this value by its name"
		case byNum[want] != "":
			fd.Got, fd.Note = fmt.Sprintf("%d (now %s)", want, byNum[want]), "renamed (the value is the same)"
		default:
			fd.Bad, fd.Note = true, "no such value in the binary"
		}
		out = append(out, fd)
	}
	return out
}
