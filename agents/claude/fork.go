package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// declaredForkParent reads the child transcript and returns the parent session ID
// named in a derived-from (via == "fork") record.
func declaredForkParent(ctx context.Context, fsys agent.FS, file, childID string) (string, error) {
	f, err := fsys.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	br := bufio.NewReaderSize(&ir.BoundedReader{Context: ctx, Reader: f}, 256*1024)
	var parent string
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var r struct {
				Type     string `json:"type"`
				Sessions []struct {
					ID  string `json:"id"`
					Via string `json:"via"`
				} `json:"sessions"`
			}
			if json.Unmarshal(line, &r) == nil && r.Type == "derived-from" {
				for _, ref := range r.Sessions {
					if ref.Via == "fork" && ref.ID != "" && ref.ID != childID {
						parent = ref.ID
					}
				}
			}
		}
		if err == io.EOF {
			return parent, nil
		}
		if err != nil {
			return "", err
		}
	}
}

func checkDeclaredForkParent(ctx context.Context, h agent.Host, parent, child agent.Summary) error {
	if child.NativeParent == "" || child.NativeParent != parent.Key.Session || child.Key.Session == parent.Key.Session ||
		child.Key.Agent != parent.Key.Agent || child.Key.Profile != parent.Key.Profile {
		return fmt.Errorf("%w: native fork parent is not declared", agent.ErrDiverged)
	}
	declared, err := declaredForkParent(ctx, h.FS(), child.Path, string(child.Key.Session))
	if err != nil {
		return err
	}
	if declared != string(parent.Key.Session) {
		return fmt.Errorf("%w: derived-from fork parent mismatch (%q vs %q)", agent.ErrDiverged, declared, parent.Key.Session)
	}
	return nil
}

// VerifyNativeFork checks Claude's derived-from (via == "fork") declaration plus exact
// shared IR node prefix between parent and child.
func (m *Module) VerifyNativeFork(ctx context.Context, h agent.Host, in agent.Install, parent, child agent.Summary) ([]agent.NativeInheritance, error) {
	if err := checkDeclaredForkParent(ctx, h, parent, child); err != nil {
		return nil, err
	}
	ps, err := m.Read(ctx, h, in, parent, ir.Cursor{})
	if err != nil {
		return nil, err
	}
	cs, err := m.Read(ctx, h, in, child, ir.Cursor{})
	if err != nil {
		return nil, err
	}
	return compareClaudeForkSegments(ps, cs)
}

// VerifyNativeForkSegments checks Claude's derived-from declaration and compares
// already-read parent and child IR segments.
func (m *Module) VerifyNativeForkSegments(ctx context.Context, h agent.Host, _ agent.Install, parent, child agent.Summary, parentSeg, childSeg ir.Segment) ([]agent.NativeInheritance, error) {
	if err := checkDeclaredForkParent(ctx, h, parent, child); err != nil {
		return nil, err
	}
	return compareClaudeForkSegments(parentSeg, childSeg)
}

func compareClaudeForkSegments(ps, cs ir.Segment) ([]agent.NativeInheritance, error) {
	var out []agent.NativeInheritance
	for i := 0; i < len(ps.Nodes) && i < len(cs.Nodes); i++ {
		pn, cn := ps.Nodes[i], cs.Nodes[i]
		if ir.ContentHash(pn) != ir.ContentHash(cn) {
			break
		}
		pa, ca := "", ""
		if pn.Native != nil {
			pa = pn.Native.Anchor
		}
		if cn.Native != nil {
			ca = cn.Native.Anchor
		}
		out = append(out, agent.NativeInheritance{
			ParentAnchor: pa,
			ChildAnchor:  ca,
			Hash:         ir.ContentHash(cn),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: native fork has no verified inherited conversation", agent.ErrDiverged)
	}
	return out, nil
}

// NativeParentGone reports whether a declared derived-from fork's parent transcript no
// longer exists anywhere under <home>/projects.
func (m *Module) NativeParentGone(ctx context.Context, h agent.Host, in agent.Install, child agent.Summary) (bool, error) {
	if child.NativeParent == "" {
		return false, nil
	}
	declared, err := declaredForkParent(ctx, h.FS(), child.Path, string(child.Key.Session))
	if err != nil {
		return false, err
	}
	if declared != string(child.NativeParent) {
		return false, fmt.Errorf("%w: native fork parent is not declared", agent.ErrDiverged)
	}
	pa, fsys := h.Path(), h.FS()
	projects := pa.Join(in.Root(home), "projects")
	dirs, err := fsys.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	targetName := string(child.NativeParent) + ".jsonl"
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if _, err := fsys.Stat(pa.Join(projects, d.Name(), targetName)); err == nil {
			return false, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}
