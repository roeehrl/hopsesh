// Command agydrift checks hopsesh's own partial schema of Antigravity's protobufs
// (agents/antigravity/pb) and the conversation databases hopsesh reads against an agy
// binary: the drift check of docs/antigravity-design.md (D2, D9). It reads the binary
// only, never runs it.
//
// agy embeds the .proto descriptors it was built with. agydrift finds them in memory (they
// are never written to a file, and never committed) and checks that every message, field
// number, wire kind, message type and repeated-ness of the partial schema, and every enum
// value hopsesh relies on, is still what hopsesh knows. It then checks the tables and
// columns hopsesh reads in a conversation's database and in a store's summaries cache
// (the CREATE TABLE statements and the column tags in the binary) against the schema
// hopsesh was tested with (agents/antigravity/testdata/<version>/*.sql).
//
//	agydrift [-agy PATH] [-testdata DIR] [-snapshots DIR]
//	agydrift -show NAME   (a message's fields or an enum's values, by full name)
//
// It prints a Markdown report and exits 1 when something no longer matches, 2 when it
// cannot check (no binary, no descriptors). With -snapshots it also writes the facts it
// compared (agy-schema.tsv, agy-db.tsv: only what hopsesh's schema names) for the drift
// probe to diff week to week. It is a development tool, not part of hopsesh.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("agydrift", flag.ContinueOnError)
	fl.SetOutput(stderr)
	bin := fl.String("agy", "", "the agy binary (default: agy on PATH)")
	testdata := fl.String("testdata", "", "the folder of the schema hopsesh was tested with (default: the newest agents/antigravity/testdata/<version> of this checkout)")
	snapshots := fl.String("snapshots", "", "a folder for the compared facts (agy-schema.tsv, agy-db.tsv)")
	show := fl.String("show", "", "print a message's fields or an enum's values from the binary, by full name, and exit")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	path := *bin
	if path == "" {
		p, err := exec.LookPath("agy")
		if err != nil {
			fmt.Fprintln(stderr, "agydrift: no agy on PATH; give -agy")
			return 2
		}
		path = p
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(stderr, "agydrift:", err)
		return 2
	}
	ix := newIndex(files(data))
	if *show != "" {
		return showName(stdout, stderr, ix, *show)
	}
	if len(ix.messages) == 0 {
		fmt.Fprintf(stderr, "agydrift: no protobuf descriptors found in %s\n", path)
		return 2
	}
	dir := *testdata
	if dir == "" {
		if dir, err = newestTestdata(); err != nil {
			fmt.Fprintln(stderr, "agydrift:", err)
			return 2
		}
	}
	tested, err := loadTested(dir)
	if err != nil {
		fmt.Fprintln(stderr, "agydrift:", err)
		return 2
	}
	r := &report{binary: path, files: ix.files, testdata: dir}
	r.schema = compareSchema(ix, schemaOf(), pb.Enums())
	r.db = compareDB(data, tested)
	r.write(stdout)
	if *snapshots != "" {
		if err := r.snapshot(*snapshots); err != nil {
			fmt.Fprintln(stderr, "agydrift:", err)
			return 2
		}
	}
	if r.failed() {
		return 1
	}
	return 0
}

// schemaOf is hopsesh's partial schema, by message name.
func schemaOf() map[string]*pb.MessageSpec {
	out := map[string]*pb.MessageSpec{}
	for _, n := range pb.Messages() {
		out[n] = pb.Schema(n)
	}
	return out
}

// newestTestdata finds agents/antigravity/testdata/<newest version> above the working
// folder (the checkout the tool runs in).
func newestTestdata() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := wd; ; d = filepath.Dir(d) {
		base := filepath.Join(d, "agents", "antigravity", "testdata")
		if ents, err := os.ReadDir(base); err == nil {
			var vs []string
			for _, e := range ents {
				if e.IsDir() {
					vs = append(vs, e.Name())
				}
			}
			if len(vs) > 0 {
				sort.Slice(vs, func(i, j int) bool { return versionLess(vs[i], vs[j]) })
				return filepath.Join(base, vs[len(vs)-1]), nil
			}
		}
		if filepath.Dir(d) == d {
			return "", errors.New("no agents/antigravity/testdata/<version> above this folder; give -testdata")
		}
	}
}

// versionLess compares dotted versions numerically ("1.5.9" < "1.5.30").
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		// A part that is not a number counts as 0.
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x < y
		}
	}
	return len(as) < len(bs)
}

// showName prints what the binary's descriptors say of one message or enum.
func showName(stdout, stderr io.Writer, ix *index, name string) int {
	if m := ix.message(name); m != nil {
		fmt.Fprintf(stdout, "message %s\n", strings.TrimPrefix(name, "."))
		for _, f := range m.GetField() {
			fmt.Fprintf(stdout, "  %d\t%s\t%s\t%s\t%s\n", f.GetNumber(), f.GetName(), strings.TrimPrefix(f.GetType().String(), "TYPE_"),
				strings.TrimPrefix(f.GetLabel().String(), "LABEL_"), strings.TrimPrefix(f.GetTypeName(), "."))
		}
		return 0
	}
	if e := ix.enums[strings.TrimPrefix(name, ".")]; e != nil {
		fmt.Fprintf(stdout, "enum %s\n", strings.TrimPrefix(name, "."))
		for _, v := range e.GetValue() {
			fmt.Fprintf(stdout, "  %d\t%s\n", v.GetNumber(), v.GetName())
		}
		return 0
	}
	var near []string
	needle := strings.ToLower(name[strings.LastIndex(name, ".")+1:])
	for n := range ix.messages {
		if strings.Contains(strings.ToLower(n), needle) {
			near = append(near, "message "+n)
		}
	}
	for n := range ix.enums {
		if strings.Contains(strings.ToLower(n), needle) {
			near = append(near, "enum "+n)
		}
	}
	sort.Strings(near)
	fmt.Fprintf(stderr, "agydrift: no message or enum %s in the binary (%d files)\n", name, ix.files)
	for i, n := range near {
		if i == 30 {
			break
		}
		fmt.Fprintln(stderr, "  ", n)
	}
	return 1
}
