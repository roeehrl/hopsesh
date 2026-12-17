package claude

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestReadOriginNotificationsAndPreviewIsolation(t *testing.T) {
	dir := path.Join("/t", t.Name(), ".claude", "projects", "-repo")
	p := writeTranscript(t, dir, "p1", []line{
		msg("user", "u1", "", "2026-10-01T10:00:00Z", "Start the task", nil),
		msg("assistant", "a1", "u1", "2026-10-01T10:00:01Z", text("Dispatching worker."), nil),
		msg("user", "n1", "a1", "2026-10-01T10:00:02Z", "Finished API schema", line{
			"origin": line{"kind": "peer", "from": "local_worker_1", "name": "api-worker", "handback": false},
		}),
		msg("user", "n2", "n1", "2026-10-01T10:00:03Z", text("Ready for review"), line{
			"origin": line{"kind": "peer", "from": "local_worker_1", "name": "api-worker", "handback": true},
		}),
		msg("user", "n3", "n2", "2026-10-01T10:00:04Z", text("<task-notification>subagent done</task-notification>"), line{
			"origin": line{"kind": "task-notification"},
		}),
		msg("assistant", "a2", "n3", "2026-10-01T10:00:05Z", text("All workers reported back."), nil),
	})

	seg, err := New().Read(context.Background(), fake, agent.Install{}, agent.Summary{Path: p}, ir.Cursor{})
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}

	var notifs []ir.Node
	for _, n := range seg.Nodes {
		if n.Kind == ir.KindNotification {
			notifs = append(notifs, n)
		}
	}
	if len(notifs) != 3 {
		t.Fatalf("expected 3 notifications, got %d (%+v)", len(notifs), seg.Nodes)
	}

	if notifs[0].Actor != ir.User || notifs[0].Peer == nil || notifs[0].Peer.Kind != "peer" ||
		notifs[0].Peer.FromID != "local_worker_1" || notifs[0].Peer.FromName != "api-worker" ||
		notifs[0].Text != "Finished API schema" {
		t.Fatalf("unexpected peer notification: %+v", notifs[0])
	}
	if notifs[1].Peer == nil || notifs[1].Peer.Kind != "handback" || notifs[1].Text != "Ready for review" {
		t.Fatalf("unexpected handback notification: %+v", notifs[1])
	}
	if notifs[2].Peer == nil || notifs[2].Peer.Kind != "task-notification" || !strings.Contains(notifs[2].Text, "subagent done") {
		t.Fatalf("unexpected task notification: %+v", notifs[2])
	}

	// Summary and preview must keep ignoring non-human notification records.
	s, err := summarize(fake.FS(), agent.PosixPath{}, p, nil, nil)
	if err != nil {
		t.Fatalf("summarize failed: %v", err)
	}
	if s.Title != "Start the task" {
		t.Fatalf("title leaked notification: got %q", s.Title)
	}
	pv, err := New().Preview(context.Background(), fake, agent.Install{}, agent.Summary{Path: p}, 10)
	if err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	for _, it := range pv.Items {
		if strings.Contains(it.Text, "Finished API schema") || strings.Contains(it.Text, "Ready for review") || strings.Contains(it.Text, "subagent done") {
			t.Fatalf("Preview leaked notification item: %+v", it)
		}
	}
}
