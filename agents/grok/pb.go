package grok

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// Minimal protobuf wire codec for Grok Build's session.sqlite blobs:
//   - ConversationTurnStructure (field 1 agentConversationTurn, field 2 shellConversationTurn)
//   - AgentConversationTurnStructure (field 1 userMessage 32B, field 2 repeated steps 32B)
//   - ShellConversationTurnStructure (field 1 shellCommand 32B, field 2 shellOutput 32B)
//   - UserMessage (field 1 text, field 2 messageId, field 4 mode, field 10 stateBlob 32B, field 25 createdAtMs, field 26 startedAtMs)
//   - ConversationStep (field 1 assistantMessage, field 2 toolCall, field 3 thinkingMessage)
//   - ConversationStateStructure (v1 manifest root: field 1 repeated promptBlob 32B, field 8 repeated turnBlob 32B, field 31 subagentStateRefs)

type protoTurn struct {
	Agent *protoAgentTurn
	Shell *protoShellTurn
}

type protoAgentTurn struct {
	UserMessage []byte // 32-byte blob ID
	Steps       [][]byte
}

type protoShellTurn struct {
	Command []byte // 32-byte blob ID
	Output  []byte // 32-byte blob ID
}

type protoUserMessage struct {
	Text        string
	MessageID   string
	Mode        uint64
	StateBlobID []byte
	CreatedAtMs uint64
	StartedAtMs uint64
}

type protoStep struct {
	Assistant *protoAssistantMsg
	ToolCall  *protoToolCall
	Thinking  *protoThinkingMsg
}

type protoAssistantMsg struct {
	Text        string
	StartedAtMs uint64
	EndedAtMs   uint64
}

type protoToolCall struct {
	ToolCallID  string
	StartedAtMs uint64
	EndedAtMs   uint64
}

type protoThinkingMsg struct {
	Text        string
	DurationMs  uint64
	StartedAtMs uint64
	EndedAtMs   uint64
}

type protoStateStructure struct {
	PromptBlobs [][]byte
	Turns       [][]byte
}

func decodeTurn(b []byte) (protoTurn, error) {
	var out protoTurn
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			at, err := decodeAgentTurn(v)
			if err != nil {
				return out, err
			}
			out.Agent = &at
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			st, err := decodeShellTurn(v)
			if err != nil {
				return out, err
			}
			out.Shell = &st
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeAgentTurn(b []byte) (protoAgentTurn, error) {
	var out protoAgentTurn
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.UserMessage = append([]byte(nil), v...)
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Steps = append(out.Steps, append([]byte(nil), v...))
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeShellTurn(b []byte) (protoShellTurn, error) {
	var out protoShellTurn
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Command = append([]byte(nil), v...)
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Output = append([]byte(nil), v...)
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeUserMessage(b []byte) (protoUserMessage, error) {
	var out protoUserMessage
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Text = v
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.MessageID = v
		case num == 4 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Mode = v
		case num == 10 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.StateBlobID = append([]byte(nil), v...)
		case num == 25 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.CreatedAtMs = v
		case num == 26 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.StartedAtMs = v
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeStep(b []byte) (protoStep, error) {
	var out protoStep
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			msg, err := decodeAssistantMsg(v)
			if err != nil {
				return out, err
			}
			out.Assistant = &msg
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			tc, err := decodeToolCall(v)
			if err != nil {
				return out, err
			}
			out.ToolCall = &tc
		case num == 3 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			tm, err := decodeThinkingMsg(v)
			if err != nil {
				return out, err
			}
			out.Thinking = &tm
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeAssistantMsg(b []byte) (protoAssistantMsg, error) {
	var out protoAssistantMsg
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Text = v
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.StartedAtMs = v
		case num == 3 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.EndedAtMs = v
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeToolCall(b []byte) (protoToolCall, error) {
	var out protoToolCall
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 57 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.ToolCallID = v
		case num == 59 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.StartedAtMs = v
		case num == 60 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.EndedAtMs = v
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeThinkingMsg(b []byte) (protoThinkingMsg, error) {
	var out protoThinkingMsg
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Text = v
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.DurationMs = v
		case num == 3 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.StartedAtMs = v
		case num == 4 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.EndedAtMs = v
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func decodeStateStructure(b []byte) (protoStateStructure, error) {
	var out protoStateStructure
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.PromptBlobs = append(out.PromptBlobs, append([]byte(nil), v...))
		case num == 8 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
			out.Turns = append(out.Turns, append([]byte(nil), v...))
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return out, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func encodeUserMessage(m protoUserMessage) []byte {
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.BytesType)
	b = protowire.AppendString(b, m.Text)
	if m.MessageID != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, m.MessageID)
	}
	if m.Mode != 0 {
		b = protowire.AppendTag(b, 4, protowire.VarintType)
		b = protowire.AppendVarint(b, m.Mode)
	}
	if len(m.StateBlobID) == 32 {
		b = protowire.AppendTag(b, 10, protowire.BytesType)
		b = protowire.AppendBytes(b, m.StateBlobID)
	}
	if m.CreatedAtMs != 0 {
		b = protowire.AppendTag(b, 25, protowire.VarintType)
		b = protowire.AppendVarint(b, m.CreatedAtMs)
	}
	if m.StartedAtMs != 0 {
		b = protowire.AppendTag(b, 26, protowire.VarintType)
		b = protowire.AppendVarint(b, m.StartedAtMs)
	}
	return b
}

func encodeAssistantStep(m protoAssistantMsg) []byte {
	var inner []byte
	inner = protowire.AppendTag(inner, 1, protowire.BytesType)
	inner = protowire.AppendString(inner, m.Text)
	if m.StartedAtMs != 0 {
		inner = protowire.AppendTag(inner, 2, protowire.VarintType)
		inner = protowire.AppendVarint(inner, m.StartedAtMs)
	}
	if m.EndedAtMs != 0 {
		inner = protowire.AppendTag(inner, 3, protowire.VarintType)
		inner = protowire.AppendVarint(inner, m.EndedAtMs)
	}
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	out = protowire.AppendBytes(out, inner)
	return out
}

func encodeThinkingStep(m protoThinkingMsg) []byte {
	var inner []byte
	inner = protowire.AppendTag(inner, 1, protowire.BytesType)
	inner = protowire.AppendString(inner, m.Text)
	if m.DurationMs != 0 {
		inner = protowire.AppendTag(inner, 2, protowire.VarintType)
		inner = protowire.AppendVarint(inner, m.DurationMs)
	}
	if m.StartedAtMs != 0 {
		inner = protowire.AppendTag(inner, 3, protowire.VarintType)
		inner = protowire.AppendVarint(inner, m.StartedAtMs)
	}
	if m.EndedAtMs != 0 {
		inner = protowire.AppendTag(inner, 4, protowire.VarintType)
		inner = protowire.AppendVarint(inner, m.EndedAtMs)
	}
	var out []byte
	out = protowire.AppendTag(out, 3, protowire.BytesType)
	out = protowire.AppendBytes(out, inner)
	return out
}

func encodeAgentTurn(userMsgID []byte, stepIDs [][]byte) []byte {
	var inner []byte
	if len(userMsgID) == 32 {
		inner = protowire.AppendTag(inner, 1, protowire.BytesType)
		inner = protowire.AppendBytes(inner, userMsgID)
	}
	for _, s := range stepIDs {
		if len(s) == 32 {
			inner = protowire.AppendTag(inner, 2, protowire.BytesType)
			inner = protowire.AppendBytes(inner, s)
		}
	}
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	out = protowire.AppendBytes(out, inner)
	return out
}

// rewriteProtoStrings rewrites string fields using fn while remapping any 32-byte blob
// reference fields through blobRemap. Unknown non-string binary fields are preserved.
func rewriteTurnBlob(b []byte, blobRemap map[string][]byte) ([]byte, bool, error) {
	changed := false
	var out []byte
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false, protowire.ParseError(n)
		}
		rawTag := b[:n]
		b = b[n:]
		if typ != protowire.BytesType || (num != 1 && num != 2) {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, false, protowire.ParseError(m)
			}
			out = append(out, rawTag...)
			out = append(out, b[:m]...)
			b = b[m:]
			continue
		}
		v, m := protowire.ConsumeBytes(b)
		if m < 0 {
			return nil, false, protowire.ParseError(m)
		}
		b = b[m:]
		rewritten, c, err := rewriteTurnInnerRefs(v, blobRemap)
		if err != nil {
			return nil, false, err
		}
		if c {
			changed = true
		}
		out = protowire.AppendTag(out, num, protowire.BytesType)
		out = protowire.AppendBytes(out, rewritten)
	}
	return out, changed, nil
}

func rewriteTurnInnerRefs(b []byte, blobRemap map[string][]byte) ([]byte, bool, error) {
	changed := false
	var out []byte
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false, protowire.ParseError(n)
		}
		rawTag := b[:n]
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, false, protowire.ParseError(m)
			}
			b = b[m:]
			if len(v) == 32 {
				if repl, ok := blobRemap[hex.EncodeToString(v)]; ok && !bytes.Equal(v, repl) {
					v = repl
					changed = true
				}
			}
			out = protowire.AppendTag(out, num, protowire.BytesType)
			out = protowire.AppendBytes(out, v)
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return nil, false, protowire.ParseError(m)
		}
		out = append(out, rawTag...)
		out = append(out, b[:m]...)
		b = b[m:]
	}
	return out, changed, nil
}

func rewriteTextBlobFields(b []byte, textFields map[protowire.Number]bool, fn func(string) string, blobRemap map[string][]byte) ([]byte, bool, error) {
	changed := false
	var out []byte
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false, protowire.ParseError(n)
		}
		rawTag := b[:n]
		b = b[n:]
		if typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, false, protowire.ParseError(m)
			}
			b = b[m:]
			if textFields[num] {
				orig := string(v)
				upd := fn(orig)
				if upd != orig {
					changed = true
					v = []byte(upd)
				}
			} else if len(v) == 32 && blobRemap != nil {
				if repl, ok := blobRemap[hex.EncodeToString(v)]; ok && !bytes.Equal(v, repl) {
					v = repl
					changed = true
				}
			}
			out = protowire.AppendTag(out, num, protowire.BytesType)
			out = protowire.AppendBytes(out, v)
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return nil, false, protowire.ParseError(m)
		}
		out = append(out, rawTag...)
		out = append(out, b[:m]...)
		b = b[m:]
	}
	return out, changed, nil
}

func rewriteStepBlob(b []byte, fn func(string) string) ([]byte, bool, error) {
	changed := false
	var out []byte
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, false, protowire.ParseError(n)
		}
		rawTag := b[:n]
		b = b[n:]
		if typ == protowire.BytesType && (num == 1 || num == 3) {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, false, protowire.ParseError(m)
			}
			b = b[m:]
			rv, c, err := rewriteTextBlobFields(v, map[protowire.Number]bool{1: true}, fn, nil)
			if err != nil {
				return nil, false, err
			}
			if c {
				changed = true
			}
			out = protowire.AppendTag(out, num, protowire.BytesType)
			out = protowire.AppendBytes(out, rv)
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return nil, false, protowire.ParseError(m)
		}
		out = append(out, rawTag...)
		out = append(out, b[:m]...)
		b = b[m:]
	}
	return out, changed, nil
}

// rootHeader is the JSON header prefix of a linear (manifestVersion 2) root blob.
type rootHeader struct {
	Version      int      `json:"version"`
	PromptPrefix []string `json:"promptPrefix"`
	SummarySlot  []string `json:"summarySlot"`
	Body         [2]int   `json:"body"`
	LastTurn     string   `json:"lastTurn,omitempty"`
	Turns        [2]int   `json:"turns"`
	Archives     [2]int   `json:"archives"`
	StructureID  string   `json:"structureId,omitempty"`
	Epoch        int      `json:"epoch,omitempty"`
}

var errBadRoot = errors.New("invalid Grok Build root blob")

func splitRootBlob(b []byte) ([]byte, []byte, error) {
	if len(b) < 4 {
		return nil, nil, errBadRoot
	}
	hlen := int(binary.LittleEndian.Uint32(b[:4]))
	if hlen < 2 || 4+hlen > len(b) {
		return nil, nil, errBadRoot
	}
	return b[4 : 4+hlen], b[4+hlen:], nil
}

func joinRootBlob(headerJSON, scalars []byte) []byte {
	out := make([]byte, 4+len(headerJSON)+len(scalars))
	binary.LittleEndian.PutUint32(out[:4], uint32(len(headerJSON)))
	copy(out[4:], headerJSON)
	copy(out[4+len(headerJSON):], scalars)
	return out
}

// stripUserQuery removes Grok Build's <timestamp> / <message_address> / <user_query>
// wrapper from a prompt blob's user text when present.
func stripUserQuery(s string) string {
	const openTag = "<user_query>"
	const closeTag = "</user_query>"
	i := strings.Index(s, openTag)
	if i < 0 {
		return s
	}
	rest := s[i+len(openTag):]
	j := strings.LastIndex(rest, closeTag)
	if j < 0 {
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(rest[:j])
}
