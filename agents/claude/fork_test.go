package claude

import (
	"context"
	"errors"
	"path"
	"reflect"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestVerifyNativeForkAndOrphans(t *testing.T) {
	cfg := path.Join("/t", t.Name(), ".claude")
	proj := path.Join(cfg, "projects", "-repo")
	in := agent.Install{Agent: id, Roots: map[string]string{home: cfg}}

	parentFile := writeTranscript(t, proj, "parent-1", []line{
		msg("user", "u1", "", "2026-10-01T10:00:00Z", "Design the API", line{"sessionId": "parent-1"}),
		msg("assistant", "a1", "u1", "2026-10-01T10:00:01Z", text("Let's use gRPC."), line{"sessionId": "parent-1"}),
		msg("user", "u2", "a1", "2026-10-01T10:02:00Z", "Parent continued here", line{"sessionId": "parent-1"}),
	})
	childFile := writeTranscript(t, proj, "fork-1", []line{
		{"type": "derived-from", "v": 1, "sessionId": "fork-1", "sessions": []line{
			{"type": "claude_code_session", "id": "parent-1", "via": "fork", "started": "2026-10-01T10:01:00Z"},
		}},
		msg("user", "fu1", "", "2026-10-01T10:00:00Z", "Design the API", line{"sessionId": "fork-1"}),
		msg("assistant", "fa1", "fu1", "2026-10-01T10:00:01Z", text("Let's use gRPC."), line{"sessionId": "fork-1"}),
		msg("user", "fu2", "fa1", "2026-10-01T10:01:30Z", "Child branched to REST", line{"sessionId": "fork-1"}),
	})

	parentInfo, err := summarize(fake.FS(), agent.PosixPath{}, parentFile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	childInfo, err := summarize(fake.FS(), agent.PosixPath{}, childFile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if childInfo.NativeParent != "parent-1" {
		t.Fatalf("expected NativeParent parent-1, got %q", childInfo.NativeParent)
	}

	parentSum := parentInfo.summary()
	childSum := childInfo.summary()

	m := New()
	ctx := context.Background()
	proof, err := m.VerifyNativeFork(ctx, fake, in, parentSum, childSum)
	if err != nil {
		t.Fatalf("VerifyNativeFork failed: %v", err)
	}
	if len(proof) != 2 {
		t.Fatalf("expected 2 inherited nodes in prefix, got %d (%+v)", len(proof), proof)
	}

	gone, err := m.NativeParentGone(ctx, fake, in, childSum)
	if err != nil || gone {
		t.Fatalf("expected NativeParentGone=false while parent exists, got gone=%v err=%v", gone, err)
	}

	// Forged child whose content does not share prefix must fail verification.
	forgedFile := writeTranscript(t, proj, "forged-1", []line{
		{"type": "derived-from", "v": 1, "sessionId": "forged-1", "sessions": []line{
			{"type": "claude_code_session", "id": "parent-1", "via": "fork"},
		}},
		msg("user", "xu1", "", "2026-10-01T10:00:00Z", "Unrelated question", line{"sessionId": "forged-1"}),
	})
	forgedInfo, _ := summarize(fake.FS(), agent.PosixPath{}, forgedFile, nil, nil)
	if _, err := m.VerifyNativeFork(ctx, fake, in, parentSum, forgedInfo.summary()); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("expected ErrDiverged for mismatched prefix, got %v", err)
	}

	// An install whose projects folder does not contain parent-1 makes NativeParentGone true.
	orphanIn := agent.Install{Agent: id, Roots: map[string]string{home: path.Join("/t", t.Name(), ".claude-orphan")}}
	gone, err = m.NativeParentGone(ctx, fake, orphanIn, childSum)
	if err != nil || !gone {
		t.Fatalf("expected NativeParentGone=true when parent absent, got gone=%v err=%v", gone, err)
	}

	// VerifyNativeForkSegments reuses pre-read segments and matches VerifyNativeFork.
	ps, err := m.Read(ctx, fake, in, parentSum, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := m.Read(ctx, fake, in, childSum, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	segProof, err := m.VerifyNativeForkSegments(ctx, fake, in, parentSum, childSum, ps, cs)
	if err != nil {
		t.Fatalf("VerifyNativeForkSegments: %v", err)
	}
	if !reflect.DeepEqual(segProof, proof) {
		t.Fatalf("segment proof mismatch: got %+v, want %+v", segProof, proof)
	}
	fs, err := m.Read(ctx, fake, in, forgedInfo.summary(), ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.VerifyNativeForkSegments(ctx, fake, in, parentSum, forgedInfo.summary(), ps, fs); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("forged VerifyNativeForkSegments = %v, want ErrDiverged", err)
	}
}
