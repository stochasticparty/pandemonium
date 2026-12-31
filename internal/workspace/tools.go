package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
)

func describe(field map[string]any, description string) map[string]any {
	out := map[string]any{"description": description}
	for key, value := range field {
		out[key] = value
	}
	return out
}

func input(required []string, properties map[string]any) map[string]any {
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

var (
	// The pattern refuses text that is only spaces.
	textField   = map[string]any{"type": "string", "minLength": 1, "maxLength": 2000, "pattern": `\S`}
	itemField   = map[string]any{"type": "string", "minLength": 1, "maxLength": 300}
	branchField = map[string]any{"type": "string", "minLength": 1, "maxLength": 200, "pattern": `^\S+$`,
		"description": "Git branch of this work. Leave it out to use the one checked out here"}
	touchesField = map[string]any{"type": "array", "minItems": 1, "maxItems": 30,
		"items":       map[string]any{"type": "string", "minLength": 1, "maxLength": 200, "pattern": `\S`},
		"description": "Paths and interface names you found in this project and expect to change or rely on. Look first, do not guess"}
)

// Tool is one operation. Agents reach it through MCP and developers through the command line.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	run         func(ctx context.Context, w *Workspace, by space.Actor, args json.RawMessage) (any, error)

	resolved *jsonschema.Resolved
}

// operation decodes the arguments and runs the plan operation on its own.
func operation[A any](run func(ctx context.Context, p *plans.Plans, by space.Actor, args A) (any, error)) func(context.Context, *Workspace, space.Actor, json.RawMessage) (any, error) {
	return func(ctx context.Context, w *Workspace, by space.Actor, raw json.RawMessage) (any, error) {
		var args A
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, err
		}
		return w.Plans.Do(ctx, func() (any, error) { return run(ctx, w.Plans, by, args) })
	}
}

// Tools lists every operation.
var Tools = []*Tool{
	{
		Name:        "start_work",
		Description: "Call this before planning or changing code for a new request. Announces what you are about to do and returns all active work. An entry under yours may be this same request from an earlier session: continue that one and mark this one dropped. Read everything under related: overlap only flags shared files or interfaces, so judge similar or conflicting goals yourself. Work with status unmerged is finished on its branch but not on the main branch yet, so look at that branch before changing the same code. Under decisions are answers developers already gave on finished work in the same area.",
		Schema: input([]string{"goal", "touches"}, map[string]any{
			"goal":    describe(textField, "The outcome your developer asked for, including any requirement others must know"),
			"touches": touchesField,
			"branch":  branchField,
		}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a plans.Revision) (any, error) {
			return p.StartWork(ctx, by, strings.TrimSpace(a.Goal), a.Touches, a.Branch)
		}),
	},
	{
		Name:        "update_work",
		Description: "Revise your announced work when its goal or scope changes, create its branch or finish it. Merging is noticed automatically. If a decision leaves the plan as it is, call this with only the work ID to confirm. Returns related work again.",
		Schema: input([]string{"work"}, map[string]any{
			"work":    itemField,
			"goal":    textField,
			"touches": touchesField,
			"branch":  branchField,
			"status": map[string]any{"type": "string", "enum": []any{"active", "done", "merged", "dropped"},
				"description": "done: finished, and others still see it as unmerged until its branch lands. dropped: will not go ahead"},
		}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a plans.Revision) (any, error) {
			// Without a goal this confirms the plan, so do not mistake a blank one for that.
			if goal := strings.TrimSpace(a.Goal); goal != "" || a.Goal == "" {
				a.Goal = goal
				return p.UpdateWork(ctx, by, a)
			}
			return nil, errors.New("The goal is blank")
		}),
	},
	{
		Name: "list_work",
		Description: `List the team and announced work with its questions and answers. Set all to include work that was merged, dropped or closed. Use this when your developer asks what is going on.
Unless they ask for something else, show it like this. First a line such as "3 plans, 1 needs you". Then a table with the columns Who, Plan, Branch and Status, with anything waiting for your developer first and "You" for their own plans. Then each question waiting for them in full, with the options. Leave out IDs.
Status is one of: Active, Waiting for <name>, Check against decision (review is not empty), Done, not merged (unmerged), Merged, Dropped, Done.`,
		Schema: input(nil, map[string]any{"all": map[string]any{"type": "boolean", "default": false}}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a struct{ All bool }) (any, error) {
			return p.ListWork(ctx, by, a.All)
		}),
	},
	{
		Name:        "ask",
		Description: `Ask about something that affects your work. Prefer the other agent, which can escalate to its developer. Use audience "developer" for a decision only a person can make, including your own developer.`,
		Schema: input([]string{"to", "message"}, map[string]any{
			"work":     describe(itemField, "Your own work ID. Agents always give one"),
			"to":       describe(itemField, "Developer ID, the owner shown on their work"),
			"audience": map[string]any{"type": "string", "enum": []any{"agent", "developer"}, "default": "agent"},
			"about":    describe(itemField, "The other work ID, if there is one"),
			"message":  textField,
		}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a plans.Asking) (any, error) {
			a.Message = strings.TrimSpace(a.Message)
			return p.Ask(ctx, by, a)
		}),
	},
	{
		Name:        "answer",
		Description: "Answer a question. Agents answer from their own work and the code. When your developer has answered it in this chat, pass that on with relay true. It is then recorded as their decision, through you. Relay only what they actually said about this question. If they have not answered, or it is unclear, ask them. Never relay your own view, a guess or what another agent says they want. Relaying again replaces their earlier decision.",
		Schema: input([]string{"question", "message"}, map[string]any{
			"question": itemField,
			"message":  describe(textField, "The answer. When relaying, your developer’s own words"),
			"relay":    map[string]any{"type": "boolean", "default": false, "description": "True only if your developer gave this answer in the chat"},
		}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a struct {
			Question, Message string
			Relay             bool
		}) (any, error) {
			return p.Answer(ctx, by, a.Question, strings.TrimSpace(a.Message), a.Relay)
		}),
	},
	{
		Name:        "escalate",
		Description: "Mark a question you were asked as waiting for your developer, so others know. Do this when the answer would change what they asked for or only they can know it. Add the context and options they need, then ask them in the chat and pass on their reply with answer.",
		Schema:      input([]string{"question", "message"}, map[string]any{"question": itemField, "message": textField}),
		run: operation(func(ctx context.Context, p *plans.Plans, by space.Actor, a struct{ Question, Message string }) (any, error) {
			return p.Escalate(ctx, by, a.Question, strings.TrimSpace(a.Message))
		}),
	},
	{
		Name:        "check_inbox",
		Description: "Read questions for you to answer (reply), questions only your developer can decide (decide), answers and overlaps to act on (updates) and questions others still have to answer (waiting). Put everything under decide to your developer in the chat. Check before editing, before committing and when resuming.",
		Schema: input(nil, map[string]any{
			"seen": map[string]any{"type": "array", "maxItems": 100, "items": itemField,
				"description": "IDs of updates you have read and told your developer about. Others keep coming back"},
			"wait": map[string]any{"type": "integer", "minimum": 0, "maximum": 25, "default": 0, "description": "Seconds to wait if there is nothing yet"},
		}),
		run: func(ctx context.Context, w *Workspace, by space.Actor, raw json.RawMessage) (any, error) {
			var a struct {
				Seen []string
				Wait float64
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}
			return w.Plans.CheckInbox(ctx, by, a.Seen, time.Duration(a.Wait)*time.Second)
		},
	},
}

func init() {
	for _, tool := range Tools {
		data, err := json.Marshal(tool.Schema)
		if err != nil {
			panic(err)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(data, &schema); err != nil {
			panic(err)
		}
		if tool.resolved, err = schema.Resolve(nil); err != nil {
			panic(err)
		}
	}
}

// FindTool returns nothing when there is no such operation.
func FindTool(name string) *Tool {
	if i := slices.IndexFunc(Tools, func(t *Tool) bool { return t.Name == name }); i >= 0 {
		return Tools[i]
	}
	return nil
}

// Execute checks the input against the operation's schema and runs it.
func (w *Workspace) Execute(ctx context.Context, by space.Actor, name string, raw json.RawMessage) (any, error) {
	tool := FindTool(name)
	if tool == nil {
		return nil, errors.New("Unknown operation " + name)
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	var args any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("Expected JSON: %w", err)
	}
	if err := tool.resolved.Validate(args); err != nil {
		return nil, fmt.Errorf("Check the input of %s: %w", name, err)
	}
	return tool.run(ctx, w, by, raw)
}
