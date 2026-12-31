package plans

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/stochasticparty/pandemonium/internal/space"
)

type QuestionResult struct {
	Question
	Space space.SyncResult `json:"space"`
}

type Asking struct {
	Work     string `json:"work"`
	To       string `json:"to"`
	Audience string `json:"audience"`
	About    string `json:"about"`
	Message  string `json:"message"`
}

func (p *Plans) Ask(ctx context.Context, by space.Actor, a Asking) (*QuestionResult, error) {
	a.Audience = cmp.Or(a.Audience, "agent")
	if a.Work == "" && (a.About == "" || by.Agent != "") {
		return nil, errors.New("Start your own work first, then ask about it")
	}
	if a.Work != "" {
		work, err := p.own(ctx, by, a.Work)
		if err != nil {
			return nil, err
		}
		if work.Status != "active" {
			return nil, errors.New("This work is done")
		}
	}
	if a.About != "" {
		about, err := p.findWork(ctx, a.About)
		if err != nil {
			return nil, err
		}
		if about.Actor.Owner != a.To {
			return nil, errors.New("That work belongs to someone else")
		}
	}
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	var team []string
	for _, person := range p.developers(state) {
		team = append(team, person.Owner)
	}
	if !slices.Contains(team, a.To) {
		return nil, errors.New("Unknown developer. The space knows " + strings.Join(team, ", "))
	}
	if a.To == by.Owner && (a.Audience == "agent") == (by.Agent != "") {
		return nil, errors.New("You cannot ask yourself. Use audience \"developer\" to ask your own developer.")
	}
	ask, err := p.space.Put(ctx, space.Tuple{
		Type: "ask", By: by, Plan: a.Work, About: a.About, To: a.To, Audience: a.Audience, Message: a.Message,
	})
	if err != nil {
		return nil, err
	}
	p.awaiting[ask.ID] = true
	return p.respond(ctx, by, ask.ID)
}

func (p *Plans) asked(ctx context.Context, actor space.Actor, id string, decided bool) (*Question, error) {
	q, err := find(ctx, p, id, "Question not found", (*State).question)
	if err != nil {
		return nil, err
	}
	if q.To != actor.Owner {
		return nil, errors.New("This question belongs to another developer")
	}
	// A developer may correct their own decision, or overrule what their agent replied.
	if q.Status != "open" && !(decided && q.Status == "answered") {
		return nil, errors.New("This question is already " + q.Status)
	}
	return q, nil
}

func (p *Plans) Answer(ctx context.Context, by space.Actor, id, message string, relay bool) (*QuestionResult, error) {
	decided := by.Agent == "" || relay
	q, err := p.asked(ctx, by, id, decided)
	if err != nil {
		return nil, err
	}
	if q.Audience == "developer" && !decided {
		return nil, errors.New("Your developer has to decide this. Ask them in the chat, then answer in their words with relay set to true.")
	}
	answer := space.Tuple{Type: "answer", By: by, Question: id, Message: message, Relayed: by.Agent != "" && relay}
	if decided && q.Answer != nil {
		answer.Replaces = []string{q.Answer.ID}
		for _, other := range q.OtherAnswers {
			answer.Replaces = append(answer.Replaces, other.ID)
		}
	}
	if _, err := p.space.Put(ctx, answer); err != nil {
		return nil, err
	}
	return p.respond(ctx, by, id)
}

func (p *Plans) Escalate(ctx context.Context, by space.Actor, id, message string) (*QuestionResult, error) {
	q, err := p.asked(ctx, by, id, false)
	if err != nil {
		return nil, err
	}
	if by.Agent == "" || q.Audience != "agent" {
		return nil, errors.New("This question is already with the developer")
	}
	if _, err := p.space.Put(ctx, space.Tuple{Type: "escalate", By: by, Question: id, Message: message}); err != nil {
		return nil, err
	}
	return p.respond(ctx, by, id)
}

func (p *Plans) respond(ctx context.Context, by space.Actor, id string) (*QuestionResult, error) {
	result, err := p.sync(ctx)
	if err != nil {
		return nil, err
	}
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	question := state.question(id)
	p.show(by, WorkView{Questions: []*Question{question}})
	return &QuestionResult{*question, result}, nil
}
