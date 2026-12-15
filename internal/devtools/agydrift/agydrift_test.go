package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
)

// The descriptors here are made up for the test (built with descriptorpb); no real
// Antigravity descriptor is used or kept.

func field(name string, num int32, typ descriptorpb.FieldDescriptorProto_Type, label descriptorpb.FieldDescriptorProto_Label, typeName string) *descriptorpb.FieldDescriptorProto {
	f := &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(num), Type: typ.Enum(), Label: label.Enum()}
	if typeName != "" {
		f.TypeName = proto.String(typeName)
	}
	return f
}

const (
	opt = descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	rpt = descriptorpb.FieldDescriptorProto_LABEL_REPEATED
)

// madeUp is a made-up .proto file: a Note with a kind, text, a stamp, tags, attributes (a
// map) and a signature, a Stamp, and an enum.
func madeUp() *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Name:    proto.String("made/up/note.proto"),
		Package: proto.String("made.up"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Note"),
				Field: []*descriptorpb.FieldDescriptorProto{
					field("kind", 1, descriptorpb.FieldDescriptorProto_TYPE_ENUM, opt, ".made.up.Kind"),
					field("text", 2, descriptorpb.FieldDescriptorProto_TYPE_STRING, opt, ""),
					field("stamp", 3, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, opt, ".made.up.Stamp"),
					field("tags", 4, descriptorpb.FieldDescriptorProto_TYPE_STRING, rpt, ""),
					field("attrs", 5, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, rpt, ".made.up.Note.AttrsEntry"),
					field("signature", 6, descriptorpb.FieldDescriptorProto_TYPE_BYTES, opt, ""),
					field("ratio", 7, descriptorpb.FieldDescriptorProto_TYPE_FLOAT, opt, ""),
				},
				NestedType: []*descriptorpb.DescriptorProto{{
					Name:    proto.String("AttrsEntry"),
					Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
					Field: []*descriptorpb.FieldDescriptorProto{
						field("key", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING, opt, ""),
						field("value", 2, descriptorpb.FieldDescriptorProto_TYPE_STRING, opt, ""),
					},
				}},
			},
			{Name: proto.String("Stamp"), Field: []*descriptorpb.FieldDescriptorProto{field("seconds", 1, descriptorpb.FieldDescriptorProto_TYPE_INT64, opt, "")}},
		},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Kind"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("KIND_UNSPECIFIED"), Number: proto.Int32(0)},
				{Name: proto.String("KIND_SHORT"), Number: proto.Int32(1)},
				{Name: proto.String("KIND_LONG"), Number: proto.Int32(2)},
			},
		}},
	}
}

// other is a second made-up file, so the scan finds more than one.
func other() *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Name:        proto.String("other/thing.proto"),
		Package:     proto.String("other"),
		MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("Thing"), Field: []*descriptorpb.FieldDescriptorProto{field("id", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING, opt, "")}}},
	}
}

// partial is the made-up file as a partial schema would know it.
func partial() map[string]*pb.MessageSpec {
	return map[string]*pb.MessageSpec{
		"made.up.Note": {Name: "made.up.Note", Fields: map[protowire.Number]pb.FieldSpec{
			1: {Name: "kind", Kind: pb.Varint},
			2: {Name: "text", Kind: pb.String},
			3: {Name: "stamp", Kind: pb.Msg, Of: "made.up.Stamp"},
			4: {Name: "tags", Kind: pb.String, Repeated: true},
			5: {Name: "attrs", Kind: pb.Msg, Of: mapEntry, Repeated: true},
			6: {Name: "signature", Kind: pb.Opaque},
			7: {Name: "ratio", Kind: pb.Fixed32},
		}},
		"made.up.Stamp": {Name: "made.up.Stamp", Fields: map[protowire.Number]pb.FieldSpec{1: {Name: "seconds", Kind: pb.Varint}}},
		mapEntry:        {Name: mapEntry, Fields: map[protowire.Number]pb.FieldSpec{1: {Name: "key", Kind: pb.String}, 2: {Name: "value", Kind: pb.String}}},
	}
}

func enums() []pb.EnumSpec {
	return []pb.EnumSpec{{Name: "made.up.Kind", Values: map[string]int32{"KIND_SHORT": 1, "KIND_LONG": 2}}}
}

// blob is a made-up binary: other bytes around serialized descriptors, as a Go
// program's read-only data holds them, then the given text.
func blob(t *testing.T, text string, fds ...*descriptorpb.FileDescriptorProto) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("\x00\x01ELF-ish header\xff\xfe some.proto strings: x.proto, \n\x05a.proto\xff")
	for _, fd := range fds {
		raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(fd)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteString("\xff\xff\x00runtime.text\x00")
	}
	b.WriteString(text)
	b.WriteString("\x00end")
	return b.Bytes()
}

func bad(fs []finding) map[string]string {
	out := map[string]string{}
	for _, f := range fs {
		if !f.ok() {
			out[f.At] = f.Note
		}
	}
	return out
}

func TestFindsDescriptors(t *testing.T) {
	fds := files(blob(t, "", madeUp(), other()))
	if len(fds) != 2 || fds["made/up/note.proto"] == nil || fds["other/thing.proto"] == nil {
		t.Fatalf("found %v", fds)
	}
	ix := newIndex(fds)
	for _, n := range []string{"made.up.Note", "made.up.Note.AttrsEntry", "made.up.Stamp", "other.Thing"} {
		if ix.message(n) == nil || ix.message("."+n) == nil {
			t.Errorf("no message %s", n)
		}
	}
	if ix.enums["made.up.Kind"] == nil {
		t.Error("no enum made.up.Kind")
	}
	if !proto.Equal(fds["made/up/note.proto"], madeUp()) {
		t.Error("the descriptor did not come back as it was")
	}
}

func TestSchemaMatches(t *testing.T) {
	ix := newIndex(files(blob(t, "", madeUp(), other())))
	fs := compareSchema(ix, partial(), enums())
	if b := bad(fs); len(b) != 0 {
		t.Fatalf("mismatches on a matching binary: %v", b)
	}
	if len(fs) != 10 {
		t.Errorf("%d facts compared, want 10 (8 fields, 2 enum values)", len(fs))
	}
}

func TestSchemaDrift(t *testing.T) {
	fd := madeUp()
	note := fd.MessageType[0]
	note.Field[1].Name = proto.String("body")                                              // 2: renamed only
	note.Field[2].TypeName = proto.String(".other.Thing")                                  // 3: another message
	note.Field[3].Label = opt.Enum()                                                       // 4: no longer repeated
	note.Field[4].Type = descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()               // 5: bytes, not a map
	note.Field[4].TypeName = nil                                                           //
	note.Field[6].Type = descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()              // 7: fixed64 now
	note.Field = append(note.Field[:5], note.Field[6:]...)                                 // 6: removed
	fd.EnumType[0].Value[1].Name = proto.String("KIND_BRIEF")                              // 1 renamed
	fd.EnumType[0].Value[2].Number = proto.Int32(3)                                        // KIND_LONG is 3
	fd.MessageType[1].Field[0].Type = descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum() // Stamp.seconds
	ix := newIndex(files(blob(t, "", fd, other())))
	schema := partial()
	schema["made.up.Gone"] = &pb.MessageSpec{Name: "made.up.Gone", Fields: map[protowire.Number]pb.FieldSpec{1: {Name: "x", Kind: pb.String}}}
	es := append(enums(), pb.EnumSpec{Name: "made.up.Kind", ByName: true, Values: map[string]int32{"KIND_SHORT": 1}}, pb.EnumSpec{Name: "made.up.Missing", Values: map[string]int32{"X": 1}})
	fs := compareSchema(ix, schema, es)
	got := bad(fs)
	want := map[string]string{
		"made.up.Note.2":          "renamed",
		"made.up.Note.3":          "another message",
		"made.up.Note.4":          "no longer repeated",
		"made.up.Note.5":          "kind changed",
		"made.up.Note.6":          "no field",
		"made.up.Note.7":          "kind changed",
		"made.up.Stamp.1":         "kind changed",
		"made.up.Gone":            "no such message",
		"made.up.Kind.KIND_LONG":  "value changed",
		"made.up.Kind.KIND_SHORT": "renamed",
		"made.up.Missing":         "no such enum",
	}
	for at, w := range want {
		if !strings.Contains(got[at], w) {
			t.Errorf("%s: note %q, want one with %q", at, got[at], w)
		}
	}
	for _, f := range fs {
		switch {
		case f.At == "made.up.Note.2" && f.Bad:
			t.Error("a renamed field is a note, not a break")
		case f.At == "made.up.Kind.KIND_SHORT" && f.Bad && !strings.Contains(f.Note, "by its name"):
			t.Error("a renamed enum value read by number is a note, not a break")
		}
	}
	var byName bool
	for _, f := range fs {
		byName = byName || f.At == "made.up.Kind.KIND_SHORT" && f.Bad && strings.Contains(f.Note, "by its name")
	}
	if !byName {
		t.Error("a renamed enum value hopsesh reads by name is a break")
	}
}

// testdata copies the schema hopsesh was tested with into a folder of the test's.
func testdata(t *testing.T) (dir, conv, sums string) {
	t.Helper()
	dir = t.TempDir()
	src := filepath.Join("..", "..", "..", "agents", "antigravity", "testdata", "1.5.30")
	for _, f := range []string{"conversation.sql", "summaries.sql"} {
		b, err := os.ReadFile(filepath.Join(src, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if f == "conversation.sql" {
			conv = string(b)
		} else {
			sums = string(b)
		}
	}
	return dir, conv, sums
}

// creates is the testdata's CREATE TABLE statements as a binary would hold them: without
// the backquotes, and without the ones named.
func creates(sqlText string, without ...string) string {
	var keep, lines []string
	for _, l := range strings.Split(sqlText, "\n") {
		if !strings.HasPrefix(l, "--") {
			lines = append(lines, l)
		}
	}
	for _, s := range strings.Split(strings.Join(lines, "\n"), ";") {
		s = strings.TrimSpace(strings.ReplaceAll(s, "`", ""))
		if !strings.HasPrefix(s, "CREATE TABLE") {
			continue
		}
		skip := false
		for _, w := range without {
			skip = skip || strings.HasPrefix(s, "CREATE TABLE "+w+" ")
		}
		if !skip {
			keep = append(keep, s)
		}
	}
	return strings.Join(keep, "\x00junk\x00") + "\x00"
}

// tags are gorm column tags for the columns of a CREATE TABLE in the testdata, as a
// record type's fields would carry them.
func tags(t *testing.T, sqlText, table string) string {
	t.Helper()
	re := regexp.MustCompile("CREATE TABLE `" + table + "` \\(([^;]*)\\);")
	m := re.FindStringSubmatch(sqlText)
	if m == nil {
		t.Fatalf("no %s in the testdata", table)
	}
	var b strings.Builder
	defs, _, _ := strings.Cut(m[1], ",PRIMARY KEY")
	for _, def := range strings.Split(defs, ",`") {
		def = strings.TrimPrefix(def, "`")
		name, rest, _ := strings.Cut(def, "`")
		tag := "column:" + name
		if strings.Contains(rest, "NOT NULL") {
			tag += ";not null"
		}
		if _, d, ok := strings.Cut(rest, "DEFAULT "); ok {
			d = strings.ReplaceAll(strings.Fields(d)[0], `"`, "'")
			tag += ";default:" + d
		}
		b.WriteString("\x03\x0aField" + `gorm:"` + tag + `"` + "\x00")
	}
	return b.String()
}

func TestDatabasesMatch(t *testing.T) {
	dir, conv, sums := testdata(t)
	tested, err := loadTested(dir)
	if err != nil {
		t.Fatal(err)
	}
	if tested.versions["conversation.sql"] != 1 || tested.versions["summaries.sql"] != 3 {
		t.Errorf("versions %v", tested.versions)
	}
	// Every table as a CREATE TABLE in the binary.
	fs := compareDB([]byte(creates(conv)+creates(sums)), tested)
	for at, n := range bad(fs) {
		if !strings.HasSuffix(at, "user_version") {
			t.Errorf("%s: %s", at, n)
		}
	}
	// steps and conversation_summaries by their column tags only, as agy 1.5.30 has them.
	fs = compareDB([]byte(creates(conv, "steps")+creates(sums, "conversation_summaries")+tags(t, conv, "steps")+tags(t, sums, "conversation_summaries")), tested)
	n := 0
	for _, f := range fs {
		if strings.HasPrefix(f.At, "steps.") && strings.HasPrefix(f.Got, "tag ") {
			n++
		}
		if !f.ok() && !strings.HasSuffix(f.At, "user_version") {
			t.Errorf("%s: %s (%s)", f.At, f.Note, f.Got)
		}
	}
	if n != 11 {
		t.Errorf("%d steps columns matched by tags, want 11", n)
	}
}

func TestDatabaseDrift(t *testing.T) {
	dir, conv, sums := testdata(t)
	tested, err := loadTested(dir)
	if err != nil {
		t.Fatal(err)
	}
	stepTags := strings.Replace(tags(t, conv, "steps"), `column:step_format;not null;default:0`, `column:step_format;not null;default:1`, 1)
	stepTags = strings.Replace(stepTags, `gorm:"column:render_info"`, "", 1)
	text := creates(conv, "steps", "gen_metadata", "trajectory_meta") + creates(sums) + stepTags +
		"CREATE TABLE IF NOT EXISTS gen_metadata (\n\tidx INTEGER PRIMARY KEY,\n\tdata BLOB\n)\x00" +
		"CREATE TABLE IF NOT EXISTS trajectory_meta (trajectory_id TEXT PRIMARY KEY, cascade_id TEXT, trajectory_type INTEGER, source TEXT, origin TEXT)\x00"
	got := bad(compareDB([]byte(text), tested))
	for at, w := range map[string]string{
		"steps.step_format":      "no column tag with the same",
		"steps.render_info":      "no CREATE TABLE and no column tag",
		"gen_metadata.size":      "the column is gone",
		"trajectory_meta.source": "the column changed",
		"trajectory_meta.origin": "a column hopsesh does not know",
	} {
		if !strings.Contains(got[at], w) {
			t.Errorf("%s: %q, want %q", at, got[at], w)
		}
	}
}

func TestRun(t *testing.T) {
	dir, conv, sums := testdata(t)
	bin := filepath.Join(t.TempDir(), "agy")
	// The made-up descriptors, and the real partial schema's names nowhere: every message
	// of hopsesh's schema is missing, which is a mismatch.
	if err := os.WriteFile(bin, blob(t, creates(conv)+creates(sums), madeUp()), 0o600); err != nil {
		t.Fatal(err)
	}
	snaps := filepath.Join(t.TempDir(), "snapshots")
	var out, errOut bytes.Buffer
	if code := run([]string{"-agy", bin, "-testdata", dir, "-snapshots", snaps}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1: %s %s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "**Mismatch:**") || !strings.Contains(out.String(), "`gemini_coder.Step` | message | (none) | no such message") {
		t.Errorf("report:\n%s", out.String())
	}
	for _, f := range []string{"agy-schema.tsv", "agy-db.tsv"} {
		if b, err := os.ReadFile(filepath.Join(snaps, f)); err != nil || !bytes.HasPrefix(b, []byte("where\thopsesh\tagy\tstate\n")) {
			t.Errorf("%s: %v %q", f, err, b)
		}
	}
	out.Reset()
	if code := run([]string{"-agy", bin, "-show", "made.up.Kind"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "2\tKIND_LONG") {
		t.Errorf("show: exit %d: %s", code, out.String())
	}
	out.Reset()
	if code := run([]string{"-agy", bin, "-show", "made.up.Note"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "5\tattrs\tMESSAGE\tREPEATED\tmade.up.Note.AttrsEntry") {
		t.Errorf("show: exit %d: %s", code, out.String())
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, []byte("no descriptors here"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"-agy", empty, "-testdata", dir}, &out, &errOut); code != 2 {
		t.Errorf("a binary without descriptors: exit %d, want 2", code)
	}
}

// TestPartialSchemaIsComparable keeps hopsesh's real partial schema in the shapes the
// comparison understands: every message a field names is in the schema, and the enums
// name the step types the module tells apart.
func TestPartialSchemaIsComparable(t *testing.T) {
	s := schemaOf()
	for name, ms := range s {
		for num, fs := range ms.Fields {
			if fs.Kind == pb.Msg && fs.Of != "" && s[fs.Of] == nil {
				t.Errorf("%s.%d names %s, which the schema does not know", name, num, fs.Of)
			}
			if k, allowed := kindName(fs.Kind); len(allowed) == 0 {
				t.Errorf("%s.%d: kind %s", name, num, k)
			}
		}
	}
	types := map[int32]bool{}
	for _, e := range pb.Enums() {
		if e.Name == "exa.cortex_pb.CortexStepType" {
			for _, v := range e.Values {
				types[v] = true
			}
		}
	}
	for _, v := range []int32{pb.StepUserInput, pb.StepPlannerResponse, pb.StepGeneric, pb.StepRunCommand, pb.StepInvokeSubagent} {
		if !types[v] {
			t.Errorf("step type %d is not in pb.Enums", v)
		}
	}
}
