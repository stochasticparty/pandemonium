package plans

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/stochasticparty/pandemonium/internal/space"
)

const relatedLimit = 50

type WaitingFor struct {
	Question string `json:"question"`
	To       string `json:"to"`
	Audience string `json:"audience"`
}

type WorkView struct {
	Work
	IdleHours  int          `json:"idleHours"`
	WaitingFor []WaitingFor `json:"waitingFor"`
	Questions  []*Question  `json:"questions"`
	Overlap    []string     `json:"overlap,omitzero"`
}

type Related struct {
	Work    []WorkView `json:"work"`
	Omitted int        `json:"omitted"`
}

type PastDecision struct {
	Question string   `json:"question"`
	Decision string   `json:"decision"`
	By       string   `json:"by"`
	Time     int64    `json:"time"`
	Overlap  []string `json:"overlap"`
}

type Report struct {
	Work      WorkView         `json:"work"`
	Yours     []WorkView       `json:"yours"`
	Related   Related          `json:"related"`
	Decisions []PastDecision   `json:"decisions"`
	Note      string           `json:"note,omitempty"`
	Space     space.SyncResult `json:"space"`
}

type Team struct {
	Project    string   `json:"project"`
	Developers []Person `json:"developers"`
}

type Listing struct {
	You   space.Actor      `json:"you"`
	Team  Team             `json:"team"`
	Work  []WorkView       `json:"work"`
	Space space.SyncResult `json:"space"`
	// Pending is what this developer has to decide, including questions about plans that are closed.
	Pending []*Question `json:"-"`
}

type Revision struct {
	Work    string   `json:"work"`
	Goal    string   `json:"goal"`
	Touches []string `json:"touches"`
	Branch  string   `json:"branch"`
	Status  string   `json:"status"`
}

func (p *Plans) view(state *State, w *Work) WorkView {
	questions := filter(state.Questions, func(q *Question) bool { return q.concerns(w.ID) })
	waiting := []WaitingFor{}
	for _, q := range questions {
		if q.Work == w.ID && q.Status == "open" {
			waiting = append(waiting, WaitingFor{q.ID, q.To, q.Audience})
		}
	}
	idle := max(0, int(time.Since(time.UnixMilli(w.Updated)).Hours()))
	return WorkView{Work: *w, IdleHours: idle, WaitingFor: waiting, Questions: questions}
}

func (p *Plans) ListWork(ctx context.Context, actor space.Actor, all bool) (*Listing, error) {
	result, err := p.sync(ctx)
	if err != nil {
		return nil, err
	}
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	listing := &Listing{You: actor, Team: Team{state.Project, p.developers(state)}, Work: []WorkView{}, Space: result}
	for _, w := range state.Work {
		if all || w.Live() {
			listing.Work = append(listing.Work, p.view(state, w))
		}
	}
	listing.Pending = filter(state.Questions, func(q *Question) bool {
		return q.Status == "open" && q.Audience == "developer" && q.To == actor.Owner
	})
	p.show(actor, listing.Work...)
	return listing, nil
}

func (p *Plans) StartWork(ctx context.Context, by space.Actor, goal string, touches []string, branch string) (*Report, error) {
	branch, err := p.space.Branch(ctx, branch)
	if err != nil {
		return nil, err
	}
	plan, err := p.space.Put(ctx, space.Tuple{Type: "plan", By: by, Goal: goal, Touches: touches, Branch: branch})
	if err != nil {
		return nil, err
	}
	return p.report(ctx, by, plan.ID)
}

func (p *Plans) UpdateWork(ctx context.Context, by space.Actor, r Revision) (*Report, error) {
	work, err := p.own(ctx, by, r.Work)
	if err != nil {
		return nil, err
	}
	// Saying done again is only a confirmation. Reopen the work first to finish it a second time.
	if r.Status == "done" && (work.Status == "unmerged" || work.Status == "merged") {
		r.Status = ""
	}
	// Agents often announce first and branch later. Never replace a branch just because of where this runs, and leave
	// closed work alone.
	if r.Branch != "" || (work.Branch == "" && (work.Status == "active" || r.Status == "active")) {
		if r.Branch, err = p.space.Branch(ctx, r.Branch); err != nil {
			return nil, err
		}
	}
	// Another branch than the one that was finished has not been checked for a merge yet.
	if r.Status == "" && r.Branch != "" && r.Branch != work.Branch && (work.Status == "unmerged" || work.Status == "merged") {
		r.Status = "done"
	}
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	// This clone may hold decisions that the agent has not been told about. Those stay under review.
	seen := p.seen(by)
	decisions := []string{}
	for _, q := range state.Questions {
		if q.concerns(work.ID) && q.decided() && slices.Contains(seen, shown(q.Answer)) {
			decisions = append(decisions, q.Answer.ID)
		}
	}
	_, err = p.space.Put(ctx, space.Tuple{
		Type: "revise", By: by, Plan: work.ID, After: work.latest, Decisions: decisions,
		Goal: r.Goal, Touches: r.Touches, Branch: r.Branch, Status: r.Status,
	})
	if err != nil {
		return nil, err
	}
	return p.report(ctx, by, work.ID)
}

func (p *Plans) own(ctx context.Context, actor space.Actor, id string) (*Work, error) {
	work, err := p.findWork(ctx, id)
	if err == nil && work.Actor.Owner != actor.Owner {
		return nil, errors.New("This work belongs to another developer")
	}
	return work, err
}

// Everything active comes back. Overlap only decides the order, so a missed match stays visible.
func (p *Plans) report(ctx context.Context, actor space.Actor, id string) (*Report, error) {
	result, err := p.sync(ctx)
	if err != nil {
		return nil, err
	}
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	mine := state.work(id)
	report := &Report{Work: p.view(state, mine), Yours: []WorkView{}, Decisions: p.decisions(state, mine.Touches), Space: result}
	others := []WorkView{}
	for _, w := range state.Work {
		if w.ID == id || !w.Live() {
			continue
		}
		view := p.view(state, w)
		if w.Actor.Owner == mine.Actor.Owner {
			report.Yours = append(report.Yours, view)
			continue
		}
		view.Overlap = overlap(mine.Touches, w.Touches)
		others = append(others, view)
	}
	slices.SortStableFunc(others, func(a, b WorkView) int {
		if x, y := len(a.Overlap) > 0, len(b.Overlap) > 0; x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Updated, a.Updated)
	})
	report.Related.Work = others[:min(len(others), relatedLimit)]
	report.Related.Omitted = len(others) - len(report.Related.Work)
	if mine.Status == "done" {
		report.Note = "No branch is recorded, so others no longer see this work. If it is not on the main branch yet, call update_work with its branch."
	}
	if actor.Agent != "" {
		var shown []string
		for _, w := range report.Related.Work {
			shown = append(shown, notice(mine, state.work(w.ID)))
		}
		p.note(actor, shown)
	}
	p.show(actor, append(append([]WorkView{report.Work}, report.Yours...), report.Related.Work...)...)
	return report, nil
}

// Finished work leaves the list, but what a developer decided there still applies.
func (p *Plans) decisions(state *State, touches []string) []PastDecision {
	out := []PastDecision{}
	for _, q := range state.Questions {
		if !q.decided() {
			continue
		}
		sources := filter([]*Work{state.work(q.Work), state.work(q.About)}, func(w *Work) bool { return w != nil })
		if len(sources) == 0 || slices.ContainsFunc(sources, (*Work).Live) {
			continue
		}
		var area []string
		for _, w := range sources {
			area = append(area, w.Touches...)
		}
		if shared := overlap(touches, unique(area)); len(shared) > 0 {
			out = append(out, PastDecision{q.Message, q.Answer.Message, q.Answer.Actor.Owner, q.Answer.Time, shared})
		}
	}
	slices.SortStableFunc(out, func(a, b PastDecision) int { return cmp.Compare(b.Time, a.Time) })
	return out[:min(len(out), 20)]
}

// notice names the pair and the version of the other plan, so a later change of scope is news again.
func notice(mine, other *Work) string { return mine.ID + ":" + other.ID + ":" + other.scope }
