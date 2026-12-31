package plans

import (
	"slices"
	"strings"

	"github.com/stochasticparty/pandemonium/internal/space"
)

// Fold turns a set of tuples into plans and questions. It is a pure function of the set: arrival order does not
// matter, so replicas holding the same tuples always agree. Rules about who may say what are applied here, on
// every replica, because there is no server to refuse a tuple.
func Fold(tuples []*space.Tuple) *State {
	valid := filter(tuples, (*space.Tuple).Valid)
	slices.SortFunc(valid, space.ByClock)
	kinds := map[string][]*space.Tuple{}
	for _, t := range valid {
		kinds[t.Type] = append(kinds[t.Type], t)
	}
	state := &State{}
	if spaces := kinds["space"]; len(spaces) > 0 {
		state.Project = spaces[0].Project
	}

	for _, root := range kinds["plan"] {
		revisions := []*space.Tuple{root}
		for _, t := range kinds["revise"] {
			if t.Plan == root.ID && t.By.Owner == root.By.Owner {
				revisions = append(revisions, t)
			}
		}
		state.Work = append(state.Work, foldWork(root, revisions, kinds["tip"], kinds["merged"]))
	}

	for _, ask := range kinds["ask"] {
		var escalations, answers []*space.Tuple
		for _, t := range kinds["escalate"] {
			if t.Question == ask.ID && t.By.Agent != "" && t.By.Owner == ask.To && ask.Audience == "agent" {
				escalations = append(escalations, t)
			}
		}
		for _, t := range kinds["answer"] {
			if t.Question == ask.ID && t.By.Owner == ask.To {
				answers = append(answers, t)
			}
		}
		state.Questions = append(state.Questions, foldQuestion(ask, escalations, answers, state.work(ask.Plan)))
	}

	for _, w := range state.Work {
		w.Review = []string{}
		for _, q := range state.Questions {
			if q.concerns(w.ID) && q.decided() && !slices.Contains(w.acknowledged, q.Answer.ID) {
				w.Review = append(w.Review, q.ID)
			}
		}
	}
	for _, t := range valid {
		person := Person{t.By.Owner, t.By.Name}
		if i := slices.IndexFunc(state.People, func(p Person) bool { return p.Owner == person.Owner }); i >= 0 {
			state.People[i] = person
		} else {
			state.People = append(state.People, person)
		}
	}
	return state
}

func foldWork(root *space.Tuple, revisions, tips, sightings []*space.Tuple) *Work {
	before := map[string]map[string]bool{}
	for _, r := range revisions {
		seen := map[string]bool{root.ID: true}
		for _, parent := range r.After {
			seen[parent] = true
			for id := range before[parent] {
				seen[id] = true
			}
		}
		before[r.ID] = seen
	}
	superseded := func(a *space.Tuple, by []*space.Tuple) bool {
		return slices.ContainsFunc(by, func(b *space.Tuple) bool { return a != b && before[b.ID][a.ID] })
	}
	// Values nobody has replaced yet. More than one means two sessions revised without seeing each other.
	heads := func(set func(*space.Tuple) bool) []*space.Tuple {
		all := filter(revisions, set)
		return filter(all, func(a *space.Tuple) bool { return !superseded(a, all) })
	}
	goals := heads(func(t *space.Tuple) bool { return t.Goal != "" })
	scopes := heads(func(t *space.Tuple) bool { return t.Touches != nil })
	states := heads(func(t *space.Tuple) bool { return t.Status != "" })

	doneIDs := ids(states)
	slices.Sort(doneIDs)
	scopeIDs := unique(append(ids(goals), ids(scopes)...))
	slices.Sort(scopeIDs)
	w := &Work{
		ID:         root.ID,
		Actor:      root.By,
		Goal:       last(goals).Goal,
		OtherGoals: []string{},
		Time:       root.Time,
		Updated:    last(revisions).Time,
		done:       strings.Join(doneIDs, "+"),
		scope:      strings.Join(scopeIDs, "+"),
		latest:     ids(filter(revisions, func(a *space.Tuple) bool { return !superseded(a, revisions) })),
	}
	for _, g := range goals {
		if g.Goal != w.Goal {
			w.OtherGoals = unique(append(w.OtherGoals, g.Goal))
		}
	}
	for _, s := range scopes {
		w.Touches = append(w.Touches, s.Touches...)
	}
	w.Touches = unique(w.Touches)
	for _, r := range revisions {
		if r.Branch != "" {
			w.Branch = r.Branch
		}
		w.acknowledged = append(w.acknowledged, r.Decisions...)
	}
	for _, t := range tips {
		if t.Plan == w.ID && t.Done == w.done && t.By.Owner == root.By.Owner {
			w.commits = append(w.commits, t.Commit)
			w.Commit = t.Commit
		}
	}

	// Every head has to agree before work counts as finished. Of two endings, keep the one others must see.
	said := func(status string) bool {
		return slices.ContainsFunc(states, func(t *space.Tuple) bool { return t.Status == status })
	}
	landed := w.Commit != "" && slices.ContainsFunc(sightings, func(t *space.Tuple) bool {
		return t.Plan == w.ID && t.Done == w.done && t.Tip == w.Commit
	})
	switch {
	case len(states) == 0 || said("active"):
		w.Status = "active"
	case said("merged"):
		w.Status = "merged"
	case !said("done"):
		w.Status = "dropped"
	case w.Branch == "":
		w.Status = "done"
	case landed:
		w.Status = "merged"
	default:
		w.Status = "unmerged"
	}
	return w
}

func foldQuestion(ask *space.Tuple, escalations, answers []*space.Tuple, asker *Work) *Question {
	q := &Question{
		ID: ask.ID, Kind: "question", From: ask.By, Work: ask.Plan, About: ask.About, To: ask.To,
		Audience: ask.Audience, Message: ask.Message, Time: ask.Time, Status: "open", OtherAnswers: []Answer{},
	}
	if len(escalations) > 0 {
		q.Audience = "developer"
		q.Escalation = &Escalation{escalations[0].By, escalations[0].Message, escalations[0].Time}
	}
	describe := func(t *space.Tuple) Answer {
		by := "agent"
		if t.Decision() {
			by = "developer"
		}
		return Answer{t.ID, t.By, by, t.Relayed && t.By.Agent != "", t.Message, t.Time}
	}
	// Once a question is with the developer, an agent's own reply can inform it but not settle it.
	var settled *space.Tuple
	if decided := filter(answers, (*space.Tuple).Decision); len(decided) > 0 {
		settled = last(decided)
	} else if q.Audience == "agent" && len(answers) > 0 {
		settled = last(answers)
	}
	var replaced []string
	for _, a := range answers {
		replaced = append(replaced, a.Replaces...)
	}
	for _, a := range answers {
		if a != settled && !slices.Contains(replaced, a.ID) {
			q.OtherAnswers = append(q.OtherAnswers, describe(a))
		}
	}
	if settled != nil {
		answer := describe(settled)
		q.Status, q.Answer = "answered", &answer
	} else if asker != nil && asker.Status != "active" {
		q.Status = "withdrawn"
	}
	return q
}
