package main

import (
	"bytes"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// agy is a Go program built with Google's protobuf runtime, which keeps every .proto
// file it was built with as a serialized FileDescriptorProto in the binary. They are
// found here in memory: never written anywhere, and never committed (D2: hopsesh keeps
// its own partial schema, and only compares it with these).

// fdFields are the top-level fields of a FileDescriptorProto and their wire types. A run
// of fields from this set, starting with field 1 (the file's name, "….proto"), is taken
// for a descriptor; it ends at the first field outside the set or a second name.
var fdFields = map[protowire.Number]protowire.Type{
	1: protowire.BytesType, 2: protowire.BytesType, 3: protowire.BytesType, 4: protowire.BytesType,
	5: protowire.BytesType, 6: protowire.BytesType, 7: protowire.BytesType, 8: protowire.BytesType,
	9: protowire.BytesType, 10: protowire.VarintType, 11: protowire.VarintType, 12: protowire.BytesType,
	14: protowire.VarintType,
}

// nameByte reports whether c may be in a .proto file's path.
func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '/' || c == '-'
}

// files finds the descriptors embedded in a binary, by file name: the longest of each
// name that parses (a run cut at an earlier field boundary when the whole one does not).
func files(data []byte) map[string]*descriptorpb.FileDescriptorProto {
	best := map[string][]byte{}
	suffix := []byte(".proto")
	for off := 0; ; {
		i := bytes.Index(data[off:], suffix)
		if i < 0 {
			break
		}
		end := off + i + len(suffix)
		off = end
		// The name's first byte: walk back over path bytes. A name is at most 126 bytes,
		// so its length fits the one byte before it, and the tag (field 1, bytes) before that.
		for start := end - len(suffix) - 1; start >= 2 && end-start <= 126; start-- {
			if int(data[start-1]) == end-start && data[start-2] == 0x0a {
				if blob := descriptorRun(data[start-2:]); blob != nil {
					name := string(data[start:end])
					if len(blob) > len(best[name]) {
						best[name] = blob
					}
				}
			}
			if !nameByte(data[start-1]) {
				break
			}
		}
	}
	out := map[string]*descriptorpb.FileDescriptorProto{}
	for name, blob := range best {
		if fd := parseFile(blob); fd != nil && fd.GetName() == name {
			out[name] = fd
		}
	}
	return out
}

// descriptorRun is the run of FileDescriptorProto fields at the start of b, or nil when
// it is no more than a name.
func descriptorRun(b []byte) []byte {
	i, names := 0, 0
	for i < len(b) {
		num, typ, n := protowire.ConsumeTag(b[i:])
		if n < 0 {
			break
		}
		if want, ok := fdFields[num]; !ok || want != typ {
			break
		}
		if num == 1 {
			if names++; names > 1 {
				break
			}
		}
		m := protowire.ConsumeFieldValue(num, typ, b[i+n:])
		if m < 0 || typ == protowire.BytesType && m > 8<<20 {
			break
		}
		i += n + m
	}
	if names == 0 || i < 8 {
		return nil
	}
	return b[:i]
}

// parseFile parses a descriptor, cutting the run back one field at a time when the whole
// does not parse (a run that took in bytes after the descriptor by chance).
func parseFile(blob []byte) *descriptorpb.FileDescriptorProto {
	var bounds []int
	for i := 0; i < len(blob); {
		_, typ, n := protowire.ConsumeTag(blob[i:])
		m := protowire.ConsumeFieldValue(0, typ, blob[i+n:])
		i += n + m
		bounds = append(bounds, i)
	}
	for k := len(bounds) - 1; k >= 0; k-- {
		fd := new(descriptorpb.FileDescriptorProto)
		if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(blob[:bounds[k]], fd); err == nil {
			return fd
		}
	}
	return nil
}

// index is every message and enum of a set of descriptors, by full name ("exa.cortex_pb.CortexStepMetadata").
type index struct {
	files    int
	messages map[string]*descriptorpb.DescriptorProto
	enums    map[string]*descriptorpb.EnumDescriptorProto
}

func newIndex(fds map[string]*descriptorpb.FileDescriptorProto) *index {
	ix := &index{files: len(fds), messages: map[string]*descriptorpb.DescriptorProto{}, enums: map[string]*descriptorpb.EnumDescriptorProto{}}
	names := make([]string, 0, len(fds))
	for n := range fds {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fd := fds[n]
		prefix := fd.GetPackage()
		for _, e := range fd.GetEnumType() {
			ix.addEnum(join(prefix, e.GetName()), e)
		}
		for _, m := range fd.GetMessageType() {
			ix.addMessage(join(prefix, m.GetName()), m)
		}
	}
	return ix
}

func join(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func (ix *index) addMessage(full string, m *descriptorpb.DescriptorProto) {
	if _, ok := ix.messages[full]; !ok {
		ix.messages[full] = m
	}
	for _, e := range m.GetEnumType() {
		ix.addEnum(full+"."+e.GetName(), e)
	}
	for _, n := range m.GetNestedType() {
		ix.addMessage(full+"."+n.GetName(), n)
	}
}

func (ix *index) addEnum(full string, e *descriptorpb.EnumDescriptorProto) {
	if _, ok := ix.enums[full]; !ok {
		ix.enums[full] = e
	}
}

// message is a message by its full name, with or without the leading dot of a type_name.
func (ix *index) message(name string) *descriptorpb.DescriptorProto {
	return ix.messages[strings.TrimPrefix(name, ".")]
}
