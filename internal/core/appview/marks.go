package appview

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Marks are what an agent draws over the window, as on a whiteboard: they point at
// something and say a sentence. They live in the window's memory only and take no input.
// Every list here is closed, and a mark's text is plain text.

// Shapes, colours, sides and kinds a mark may name.
var (
	Shapes = []string{"pointer", "outline", "circle", "highlight", "underline", "arrow", "note", "step", "stroke"}
	Colors = []string{"accent", "red", "green", "yellow", "blue"}
	Sides  = []string{"top", "right", "bottom", "left"}
	Kinds  = []string{"button", "menuitem", "tab", "heading", "field", "column", "row", "toolbar", "link", "any"}
	Ops    = []string{"add", "replace", "clear"}
)

// Target is the control a mark is on: by the stable name Look gives (ID), or by the label
// a person sees (Text), narrowed by Kind and Nth.
type Target struct {
	ID    string `json:"id,omitempty"`
	Text  string `json:"text,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Nth   int    `json:"nth,omitempty"`
	Exact bool   `json:"exact,omitempty"`
}

// MarkSpec is one mark.
type MarkSpec struct {
	ID     string  `json:"id"`
	Shape  string  `json:"shape"`
	Target *Target `json:"target,omitempty"`
	// At is a place, as fractions of the window's content area.
	At []float64 `json:"at,omitempty"`
	// Points are a stroke's, as fractions of the target's box, or of the content area
	// when there is no target.
	Points [][]float64 `json:"points,omitempty"`
	Text   string      `json:"text,omitempty"`
	Color  string      `json:"color,omitempty"`
	Side   string      `json:"side,omitempty"`
	// Number is a step's.
	Number int `json:"number,omitempty"`
	// TTL is how long the mark stays, in seconds.
	TTL int `json:"ttl_s,omitempty"`
}

// MarkBody is a mark intent's body: add marks, replace all of this agent's marks, or clear
// some (IDs) or all.
type MarkBody struct {
	Op    string     `json:"op"`
	Marks []MarkSpec `json:"marks,omitempty"`
	IDs   []string   `json:"ids,omitempty"`
}

// Limits of marks.
const (
	MinMarkTTL     = 2
	MaxMarkTTL     = 900
	DefaultMarkTTL = 120
)

func unit(v []float64) bool {
	if len(v) != 2 {
		return false
	}
	for _, x := range v {
		if x < 0 || x > 1 || x != x {
			return false
		}
	}
	return true
}

// CheckMarks reads and checks a mark intent's body. The server checks what the agent sent
// and the app checks again what arrived.
func CheckMarks(raw json.RawMessage) (MarkBody, error) {
	var b MarkBody
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("marks: %v", err)
	}
	if b.Op == "" {
		b.Op = "add"
	}
	if !contains(Ops, b.Op) {
		return b, fmt.Errorf("op is one of %s", strings.Join(Ops, ", "))
	}
	if b.Op == "clear" {
		if len(b.Marks) > 0 {
			return b, fmt.Errorf("clear takes ids, not marks")
		}
	} else if len(b.Marks) == 0 {
		return b, fmt.Errorf("no marks")
	}
	if len(b.Marks) > MaxMarks || len(b.IDs) > MaxOnScreen {
		return b, fmt.Errorf("at most %d marks in one call", MaxMarks)
	}
	for i, id := range b.IDs {
		b.IDs[i] = Plain(id, 40)
	}
	seen := map[string]bool{}
	steps := 0
	for i := range b.Marks {
		m := &b.Marks[i]
		if m.ID == "" {
			m.ID = fmt.Sprintf("m%d", i+1)
		}
		m.ID = Plain(m.ID, 40)
		where := "mark " + m.ID
		switch {
		case seen[m.ID]:
			return b, fmt.Errorf("%s is given twice", where)
		case !contains(Shapes, m.Shape):
			return b, fmt.Errorf("%s: shape is one of %s", where, strings.Join(Shapes, ", "))
		case m.Color != "" && !contains(Colors, m.Color):
			return b, fmt.Errorf("%s: color is one of %s", where, strings.Join(Colors, ", "))
		case m.Side != "" && !contains(Sides, m.Side):
			return b, fmt.Errorf("%s: side is one of %s", where, strings.Join(Sides, ", "))
		case len([]rune(m.Text)) > MaxText:
			return b, fmt.Errorf("%s: text is at most %d characters", where, MaxText)
		case m.At != nil && !unit(m.At):
			return b, fmt.Errorf("%s: at is [x, y], each from 0 to 1", where)
		case m.TTL != 0 && (m.TTL < MinMarkTTL || m.TTL > MaxMarkTTL):
			return b, fmt.Errorf("%s: ttl_s is from %d to %d", where, MinMarkTTL, MaxMarkTTL)
		case m.Number < 0 || m.Number > 99:
			return b, fmt.Errorf("%s: number is from 1 to 99", where)
		}
		seen[m.ID] = true
		m.Text = Plain(m.Text, MaxText)
		if m.TTL == 0 {
			m.TTL = DefaultMarkTTL
		}
		if t := m.Target; t != nil {
			if (t.ID == "") == (t.Text == "") {
				return b, fmt.Errorf("%s: a target is an id or a text", where)
			}
			if t.Kind != "" && !contains(Kinds, t.Kind) {
				return b, fmt.Errorf("%s: kind is one of %s", where, strings.Join(Kinds, ", "))
			}
			if t.Nth < 0 || t.Nth > 500 || len(t.ID) > maxValue || len([]rune(t.Text)) > MaxText {
				return b, fmt.Errorf("%s: not a target hopsesh takes", where)
			}
			t.ID, t.Text = Plain(t.ID, maxValue), Plain(t.Text, MaxText)
		}
		if m.Shape == "stroke" {
			if len(m.Points) < 2 || len(m.Points) > MaxPoints {
				return b, fmt.Errorf("%s: a stroke has 2 to %d points", where, MaxPoints)
			}
			for _, p := range m.Points {
				if !unit(p) {
					return b, fmt.Errorf("%s: a point is [x, y], each from 0 to 1", where)
				}
			}
		} else {
			if len(m.Points) > 0 {
				return b, fmt.Errorf("%s: only a stroke has points", where)
			}
			if m.Target == nil && m.At == nil && m.Shape != "note" {
				return b, fmt.Errorf("%s: needs a target or a place (at)", where)
			}
		}
		if m.Shape == "step" {
			steps++
			if m.Number == 0 {
				m.Number = steps
			}
		}
	}
	return b, nil
}

// LookBody is what a look asks for beyond the typed state.
type LookBody struct {
	// Controls: the labels of buttons, tabs, headings, fields, columns and rows, each with
	// its kind, place and stable name.
	Controls bool `json:"controls,omitempty"`
	// Content: what the window shows as text, and what its fields hold (never a password
	// field's).
	Content bool `json:"content,omitempty"`
}

// Limits of what a look returns (the owner's decision is that an agent may read all the
// window shows; these only bound the size of one answer).
const (
	LookControls = 400
	LookText     = 40000
)
