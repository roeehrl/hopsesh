package claude

import (
	"context"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Claude Code moves a session's transcript to the new folder's project when the session
// changes working folder; hopsesh's files beside the old one are reported with where they
// belong.
func TestListReportsLineageLeftBehindByAMovedTranscript(t *testing.T) {
	fh, h, in, byID := setup(t)
	const demo = "/home/u/.claude/projects/-home-u-git-demo/"
	const other = "/home/u/.claude/projects/-home-u-git-other/"
	ctx := context.Background()
	if err := fh.FS().Rename(byID[s1].Path, other+s1+".jsonl"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	fh.Put(demo+s1+".jsonl.hopsesh.json", []byte("{}"), now)
	fh.Put(demo+s1+".jsonl.hopsesh-tree.json", []byte("{}"), now)
	// Beside its transcript: not a stray.
	fh.Put(demo+s2+".jsonl.hopsesh.json", []byte("{}"), now)
	// A transcript gone from every folder.
	const gone = "0b6c6a8e-1d2f-4c3b-9a7e-5f4d3c2b1a09"
	fh.Put(demo+gone+".jsonl.hopsesh.json", []byte("{}"), now)

	l, err := New().List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]agent.StrayFile{}
	for _, s := range l.Strays {
		got[s.Path] = s
	}
	if len(got) != 3 {
		t.Fatalf("strays %+v", l.Strays)
	}
	for _, suf := range []string{".jsonl.hopsesh.json", ".jsonl.hopsesh-tree.json"} {
		if s := got[demo+s1+suf]; s.Session != s1 || s.Want != other+s1+suf || s.Why != "" {
			t.Fatalf("%s: %+v", suf, s)
		}
	}
	if s := got[demo+gone+".jsonl.hopsesh.json"]; s.Want != "" || s.Why == "" {
		t.Fatalf("no transcript: %+v", s)
	}

	// The transcript's new folder has a lineage of its own: the old one is not moved over it.
	fh.Put(other+s1+".jsonl.hopsesh.json", []byte("{}"), now)
	l, _ = New().List(ctx, h, in)
	for _, s := range l.Strays {
		if s.Path == demo+s1+".jsonl.hopsesh.json" && (s.Want != "" || s.Why == "") {
			t.Fatalf("occupied: %+v", s)
		}
	}

	// Both transcripts there (Claude Code left the old one): the files stay with the one
	// they are beside, and nothing is a stray.
	fh.Put(demo+s1+".jsonl", []byte(`{"type":"user","sessionId":"`+s1+`","cwd":"/home/u/git/demo","message":{"role":"user","content":"hi"},"uuid":"u1"}`+"\n"), now)
	l, _ = New().List(ctx, h, in)
	for _, s := range l.Strays {
		if s.Session == s1 {
			t.Fatalf("both transcripts: %+v", s)
		}
	}
}
