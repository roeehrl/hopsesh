package antigravity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// A conversation continued from another agent is a new conversation in agy's store
// (decision D4), made the way a move installs one: hopsesh's conversation file at the
// anchor, the annotation with its title, then the database made from the file
// (AfterInstall: only where none is and no program has it open). An existing
// conversation is never written, so a writer only makes new ones (Profile.PortableAppend
// is false): a return to a conversation continued here before starts a new one that
// continues it.
//
// The conversation holds text only: one USER_INPUT step per prompt (the text as typed,
// in user_response and one item) and one PLANNER_RESPONSE step per reply (response and
// modified_response, as agy writes them), each done, step format 0, with its time in its
// metadata (copied to the steps' metadata column, as agy does). Earlier tool calls and
// their results arrive as text in the replies (the core's rendering, Profile.NativeReplay
// false): Gemini needs a thought signature on every function call in a history, which
// hopsesh cannot make. There is no model call (gen_metadata) and no executor state
// (executor_metadata); the trajectory names the folder and agy's project for a
// conversation outside one. Every id and time is made from the request, so writing the
// same request again gives the same rows: a recovery checks the placed file against it.

var (
	_ agent.Writer         = (*Module)(nil)
	_ agent.WriteRecoverer = (*Module)(nil)
)

// writtenSource is trajectory_meta.source of a conversation agy's CLI started.
const writtenSource = pb.TrajectoryCLI

// Step sources (CortexStepSource): the person, and the model.
const (
	sourceUser  = pb.SourceUser
	sourceModel = pb.SourceModel
)

// stepDone is CORTEX_STEP_STATUS_DONE.
const stepDone = pb.StatusDone

// Profile is the fallback window (the core reads a write's real one from ContextCapacity),
// tool calls as text, and no appends to an existing conversation.
func (*Module) Profile(agent.Install) ir.Profile {
	return ir.Profile{Window: ir.FallbackWindow}
}

// Write makes a new conversation in agy's store from the request, under the id the core
// chose when it is one of Antigravity's, else one made from the operation's.
func (m *Module) Write(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Mode != ir.WriteNew {
		return ir.WriteResult{}, fmt.Errorf("%w: hopsesh does not add to an existing Antigravity conversation; it continues it in a new one", agent.ErrUnsupported)
	}
	if strings.TrimSpace(req.Header.CWD) == "" {
		return ir.WriteResult{}, errors.New("an Antigravity conversation needs a folder")
	}
	capacity, err := m.ContextCapacity(ctx, h, in, nil)
	if err != nil {
		return ir.WriteResult{}, err
	}
	if err := capacity.Check(req.Items); err != nil {
		return ir.WriteResult{}, err
	}
	sid := writtenID(req)
	if sid == "" {
		sid = m.NewSessionID(in, time.Now())
	}
	w, err := render(h, req, sid, time.Now())
	if err != nil {
		return ir.WriteResult{}, err
	}
	if err := m.placeWritten(ctx, h, in, w); err != nil {
		return ir.WriteResult{}, err
	}
	return m.installWritten(ctx, h, in, w)
}

// RecoverWrite finishes a Write that was interrupted: it finds the conversation by the id
// Write gave it, checks the file Write placed is the one the request makes (placing it
// when Write had not), makes its database when there is none, and returns the result
// Write would have. A database there with other rows is ErrDiverged.
func (m *Module) RecoverWrite(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Mode != ir.WriteNew {
		return ir.WriteResult{}, fmt.Errorf("%w: hopsesh does not add to an existing Antigravity conversation", agent.ErrUnsupported)
	}
	sid := writtenID(req)
	if sid == "" {
		return ir.WriteResult{}, fmt.Errorf("%w: the interrupted write named no conversation and no operation", agent.ErrNotFound)
	}
	anchor := anchorOf(h, in, sid)
	placed, err := readConvFile(h, anchor)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		w, err := render(h, req, sid, time.Now())
		if err != nil {
			return ir.WriteResult{}, err
		}
		if err := m.placeWritten(ctx, h, in, w); err != nil {
			return ir.WriteResult{}, err
		}
		return m.installWritten(ctx, h, in, w)
	case err != nil:
		return ir.WriteResult{}, err
	}
	base := time.Now()
	if tr := placed.Rows["trajectory_metadata_blob"]; len(tr) > 0 {
		if b, ok := tr[0][1].([]byte); ok {
			if t, err := pb.ReadTrajectory(b); err == nil && !t.CreatedAt.IsZero() {
				base = t.CreatedAt
			}
		}
	}
	w, err := render(h, req, sid, base)
	if err != nil {
		return ir.WriteResult{}, err
	}
	got, _ := agent.ReadNative(ctx, h.FS(), anchor)
	if !bytes.Equal(got, w.body) {
		return ir.WriteResult{}, fmt.Errorf("%w: %s is not the conversation the interrupted write placed", agent.ErrDiverged, anchor)
	}
	return m.installWritten(ctx, h, in, w)
}

// writtenID is the id Write gives the conversation: the one the core asked for when it
// is one of Antigravity's (a UUID), else one made from the operation's, so a recovery
// finds it; "" when the request has neither.
func writtenID(req ir.WriteRequest) agent.SessionID {
	if uuidRE(req.SessionID) {
		return agent.SessionID(strings.ToLower(req.SessionID))
	}
	if req.OperationID == "" {
		return ""
	}
	return agent.SessionID(derivedID(req.OperationID, "conversation"))
}

// written is a conversation as Write makes it: its file (hopsesh's conversation file),
// its annotation (none without a title) and which item each step carries (by its
// node's anchor).
type written struct {
	sid        agent.SessionID
	conv       convFile
	body       []byte
	annotation []byte
	provenance map[string]ir.Item
}

// render makes the conversation req asks for, as id sid. The conversation's time is the
// first item's, else the source's creation, else base; an item with no time takes the
// one before it, and every step is at least as late as the one before.
func render(h agent.Host, req ir.WriteRequest, sid agent.SessionID, base time.Time) (*written, error) {
	created := req.Header.Created
	for _, it := range req.Items {
		if !it.Time.IsZero() {
			created = it.Time
			break
		}
	}
	if created.IsZero() {
		created = base
	}
	created = created.UTC()
	storeName := storeCLI
	if slicesHasStore(req.TargetStore) {
		storeName = req.TargetStore
	}
	defProj := defaultProjectFor(storeName)
	w := &written{sid: sid, provenance: map[string]ir.Item{}}
	conv := convFile{Header: convHeader{ID: string(sid), Store: storeName, UserVersion: convUserVersion}, Rows: map[string][][]any{}}
	uri := fileURI(h, req.Header.CWD)
	trajB := new(pb.Builder)
	ws := new(pb.Builder).String(1, uri)
	if req.Header.GitBranch != "" {
		ws.String(4, req.Header.GitBranch)
	}
	trajB.Message(1, ws)
	seenURIs := map[string]bool{uri: true}
	var extraURIs []string
	for _, ad := range req.AddedDirs {
		if strings.TrimSpace(ad) == "" {
			continue
		}
		au := fileURI(h, ad)
		if !seenURIs[au] {
			seenURIs[au] = true
			extraURIs = append(extraURIs, au)
			trajB.Message(1, new(pb.Builder).String(1, au))
		}
	}
	trajB.Message(2, timestamp(created))
	isChild := req.ParentID != "" && req.Edge != ir.EdgeFork
	rootID := string(sid)
	source := rootSourceFor(storeName)
	if isChild {
		if req.RootID != "" {
			rootID = req.RootID
		} else {
			rootID = req.ParentID
		}
		source = pb.TrajectorySubagent
		depth := req.Depth
		if depth < 1 {
			depth = 1
		}
		conv.Header.Parent = req.ParentID
		conv.Header.Root = rootID
		typeName := firstNonEmptyStr(req.TypeName, "general")
		role := firstNonEmptyStr(req.Role, req.Name, req.Header.Title, "worker")
		subSpec := new(pb.Builder).String(1, typeName).String(2, role)
		if req.Header.Title != "" {
			subSpec.String(3, req.Header.Title)
		}
		if req.Edge == ir.EdgeSubagent {
			subSpec.Varint(4, 1)
		}
		subSpec.String(6, uri)
		trajB.String(5, req.ParentID).String(6, rootID).String(7, uri)
		for _, eu := range extraURIs {
			trajB.String(7, eu)
		}
		trajB.Message(8, subSpec).Varint(17, uint64(depth)).String(18, defProj)
	} else {
		trajB.String(6, rootID).String(7, uri)
		for _, eu := range extraURIs {
			trajB.String(7, eu)
		}
		trajB.String(18, defProj)
	}
	traj := trajB.Encode()
	conv.Rows["trajectory_meta"] = [][]any{{derivedID(string(sid), "trajectory"), string(sid), int64(pb.TrajectoryCascade), int64(source)}}
	conv.Rows["trajectory_metadata_blob"] = [][]any{{"main", traj}}
	last := created
	var idx int64
	for _, it := range req.Items {
		if strings.TrimSpace(it.Text) == "" {
			continue // nothing a reader would see
		}
		at := it.Time.UTC()
		if at.Before(last) {
			at = last
		}
		last = at
		var payload, meta []byte
		typ := pb.StepPlannerResponse
		if it.Role == ir.RoleUser {
			typ = pb.StepUserInput
			m := new(pb.Builder).Message(1, timestamp(at)).Varint(3, sourceUser)
			in := new(pb.Builder).String(2, it.Text).Message(3, new(pb.Builder).String(1, it.Text))
			meta = m.Encode()
			payload = new(pb.Builder).Varint(1, uint64(typ)).Varint(4, stepDone).Message(5, m).Message(19, in).Encode()
		} else {
			m := new(pb.Builder).Message(1, timestamp(at)).Varint(3, sourceModel)
			pr := new(pb.Builder).String(1, it.Text).String(8, it.Text)
			meta = m.Encode()
			payload = new(pb.Builder).Varint(1, uint64(typ)).Varint(4, stepDone).Message(5, m).Message(20, pr).Encode()
		}
		if err := pb.Check(payload, pb.StepMessage); err != nil {
			return nil, err
		}
		conv.Rows["steps"] = append(conv.Rows["steps"], []any{idx, int64(typ), int64(stepDone), int64(0), meta, nil, nil, nil, nil, payload, int64(stepFormat)})
		w.provenance[fmt.Sprintf("step:%d", idx)] = it
		idx++
	}
	body, err := conv.encode()
	if err != nil {
		return nil, err
	}
	w.conv, w.body = conv, body
	if t := strings.TrimSpace(req.Header.Title); t != "" {
		if w.annotation, err = withTitle(nil, t); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// timestamp is a google.protobuf.Timestamp.
func timestamp(t time.Time) *pb.Builder {
	return new(pb.Builder).Varint(1, uint64(t.Unix())).Varint(2, uint64(t.Nanosecond()))
}

// fileURI is a folder as agy records a workspace: a file:// URI, percent-encoded.
func fileURI(h agent.Host, dir string) string {
	p := dir
	if h.Path().Sep() == `\` {
		p = "/" + strings.ReplaceAll(p, `\`, "/") // C:\src → /C:/src
	}
	return "file://" + uriEscape(p)
}

// placeWritten places the conversation's file and its annotation, refusing a
// conversation that is there already (a database, or another file at its anchor).
func (m *Module) placeWritten(ctx context.Context, h agent.Host, in agent.Install, w *written) error {
	if _, err := locate(h, in, w.sid); err == nil {
		return fmt.Errorf("%w: the Antigravity conversation %s is already here", agent.ErrDiverged, w.sid)
	} else if !errors.Is(err, agent.ErrNotFound) {
		return err
	}
	anchor := anchorOf(h, in, w.sid)
	if got, err := agent.ReadNative(ctx, h.FS(), anchor); err == nil && !bytes.Equal(got, w.body) {
		return fmt.Errorf("%w: %s holds another conversation", agent.ErrDiverged, anchor)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	st, _ := storeOf(h, in, w.conv.Header.Store)
	if w.annotation != nil {
		if err := h.FS().WriteFile(st.annotation(h, string(w.sid)), w.annotation, 0o600); err != nil {
			return err
		}
	}
	return h.FS().WriteFile(anchor, w.body, 0o600)
}

// installWritten makes the placed conversation's database, and reads it back for the
// result: the stamp the write left (a stamp no state has when it holds more than the
// write's steps, so undo refuses to delete it without force) and each step's item.
func (m *Module) installWritten(ctx context.Context, h agent.Host, in agent.Install, w *written) (ir.WriteResult, error) {
	key := agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: w.sid}
	if err := m.AfterInstall(ctx, h, in, key, agent.Placement{Key: key}); err != nil {
		return ir.WriteResult{}, err
	}
	stamp, stampErr := m.SessionStamp(ctx, h, in, w.sid)
	anchor := anchorOf(h, in, w.sid)
	seg, err := m.Read(ctx, h, in, agent.Summary{Key: key, Path: anchor}, ir.Cursor{})
	if err != nil {
		return ir.WriteResult{}, err
	}
	res := ir.WriteResult{SessionID: string(w.sid), Path: anchor, To: seg.Cursor.Offset, Cursor: seg.Cursor}
	if stampErr == nil {
		if stamp != w.conv.stamp() {
			stamp = usedSince
		}
		res.Stamp = string(stamp)
	}
	for _, n := range seg.Nodes {
		if n.Native == nil {
			continue
		}
		if it, ok := w.provenance[n.Native.Anchor]; ok {
			res.Projection = append(res.Projection, ir.ProjectionFor(n, it))
		}
	}
	return res, nil
}

// usedSince is the stamp a written conversation gets when it held more than the write's
// steps when its stamp was read: no state of a conversation has it.
const usedSince agent.SessionStamp = "steps1:used-since-written"
