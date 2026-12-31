package space

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// Agent is the coding agent acting for a developer. It is null in JSON when the developers act themselves.
type Agent string

func (a Agent) MarshalJSON() ([]byte, error) {
	if a == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(a))
}

func (a *Agent) UnmarshalJSON(data []byte) error {
	var name *string
	if err := json.Unmarshal(data, &name); err != nil {
		return err
	}
	*a = ""
	if name != nil {
		*a = Agent(*name)
	}
	return nil
}

type Actor struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	Agent Agent  `json:"agent"`
}

func (a Actor) label() string {
	if a.Agent != "" {
		return string(a.Agent)
	}
	return a.Name
}

// Identity tells an agent from its developer, and from a developer whose ID happens to end in "agent".
func (a Actor) Identity() string {
	if a.Agent != "" {
		return a.Owner + "/agent"
	}
	return a.Owner
}

// Tuple is one immutable record. Which fields matter depends on Type.
type Tuple struct {
	V    int    `json:"v"`
	App  string `json:"app,omitempty"`
	Type string `json:"type"`
	By   Actor  `json:"by"`

	Project string   `json:"project,omitempty"`
	Goal    string   `json:"goal,omitempty"`
	Touches []string `json:"touches,omitzero"`
	Branch  string   `json:"branch,omitempty"`
	Status  string   `json:"status,omitempty"`

	Plan      string   `json:"plan,omitempty"`
	After     []string `json:"after,omitzero"`
	Decisions []string `json:"decisions,omitzero"`
	Done      string   `json:"done,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Tip       string   `json:"tip,omitempty"`
	Into      string   `json:"into,omitempty"`

	About    string   `json:"about,omitempty"`
	To       string   `json:"to,omitempty"`
	Audience string   `json:"audience,omitempty"`
	Message  string   `json:"message,omitempty"`
	Question string   `json:"question,omitempty"`
	Relayed  bool     `json:"relayed,omitempty"`
	Replaces []string `json:"replaces,omitzero"`

	Clock int64  `json:"clock"`
	Time  int64  `json:"time"`
	Nonce string `json:"nonce"`

	ID string `json:"-"`
	// What was actually stored, including anything this version does not know about.
	raw []byte
	// A newer version wrote something this one cannot interpret.
	unreadable bool
}

const (
	Format       = 1
	maxTupleSize = 65536
	maxClock     = 1<<53 - 1
)

func tupleID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// Anyone with push access can write here. Skip files whose name does not match their content or that do not parse.
func parseTuple(id string, raw []byte) *Tuple {
	if len(raw) > maxTupleSize || tupleID(raw) != id {
		return nil
	}
	// The envelope comes first, so a record from a newer version can still say who wrote it and with what.
	var envelope struct {
		V     int    `json:"v"`
		App   string `json:"app"`
		Type  string `json:"type"`
		By    Actor  `json:"by"`
		Clock int64  `json:"clock"`
		Time  int64  `json:"time"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil
	}
	e := envelope
	if e.V < 1 || e.Type == "" || e.By.Owner == "" || e.By.Name == "" || e.Clock < 0 || e.Clock > maxClock {
		return nil
	}
	tuple := &Tuple{}
	if e.V > Format || json.Unmarshal(raw, tuple) != nil {
		tuple = &Tuple{V: e.V, App: e.App, Type: e.Type, By: e.By, Clock: e.Clock, Time: e.Time, unreadable: true}
	}
	tuple.ID = id
	tuple.raw = raw
	return tuple
}

func (t *Tuple) encode() ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(t)
	return out.Bytes(), err
}

func ByClock(a, b *Tuple) int {
	if a.Clock != b.Clock {
		if a.Clock < b.Clock {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func text(values ...string) bool {
	for _, value := range values {
		if value == "" || utf8.RuneCountInString(value) > 4000 {
			return false
		}
	}
	return true
}

func optional(values ...string) bool {
	for _, value := range values {
		if value != "" && !text(value) {
			return false
		}
	}
	return true
}

func validTouches(touches []string) bool {
	return len(touches) > 0 && len(touches) <= 100 && !slices.ContainsFunc(touches, func(t string) bool {
		return t == "" || utf8.RuneCountInString(t) > 200
	})
}

// Valid reports whether this version understands the tuple. Every replica ignores the others in the same way.
func (t *Tuple) Valid() bool {
	if t.unreadable {
		return false
	}
	switch t.Type {
	case "space":
		return text(t.Project)
	case "plan":
		return text(t.Goal) && validTouches(t.Touches) && optional(t.Branch)
	case "revise":
		return text(t.Plan) && t.After != nil && t.Decisions != nil && optional(t.Goal, t.Branch) &&
			(t.Touches == nil || validTouches(t.Touches)) &&
			slices.Contains([]string{"", "active", "done", "merged", "dropped"}, t.Status)
	// The tool writes these two itself, for one particular time the work was marked done: the newest commit of
	// finished work, and the sighting of it on the main branch.
	case "tip":
		return text(t.Plan, t.Done, t.Commit)
	case "merged":
		return text(t.Plan, t.Done, t.Tip, t.Into)
	case "ask":
		return text(t.To, t.Message) && optional(t.Plan, t.About) && (t.Audience == "agent" || t.Audience == "developer")
	case "escalate", "answer":
		return text(t.Question, t.Message)
	}
	return false
}

// A decision comes from a developer, directly or in words their agent passed on from the chat.
func (t *Tuple) Decision() bool { return t.By.Agent == "" || t.Relayed }
