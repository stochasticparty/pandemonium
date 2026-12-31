package plans

import (
	"slices"

	"github.com/stochasticparty/pandemonium/internal/space"
)

type Person struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

type Work struct {
	ID         string      `json:"id"`
	Actor      space.Actor `json:"actor"`
	Goal       string      `json:"goal"`
	OtherGoals []string    `json:"otherGoals"`
	Touches    []string    `json:"touches"`
	Branch     string      `json:"branch,omitempty"`
	Commit     string      `json:"commit,omitempty"`
	Status     string      `json:"status"`
	Time       int64       `json:"time"`
	Updated    int64       `json:"updated"`
	Review     []string    `json:"review"`

	commits      []string
	done         string
	scope        string
	latest       []string
	acknowledged []string
}

// Live work is what others still have to reckon with: under way, or finished on a branch that has not landed.
func (w *Work) Live() bool { return w.Status == "active" || w.Status == "unmerged" }

type Answer struct {
	ID      string      `json:"id"`
	Actor   space.Actor `json:"actor"`
	By      string      `json:"by"`
	Relayed bool        `json:"relayed"`
	Message string      `json:"message"`
	Time    int64       `json:"time"`
}

type Escalation struct {
	Actor   space.Actor `json:"actor"`
	Message string      `json:"message"`
	Time    int64       `json:"time"`
}

type Question struct {
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	From         space.Actor `json:"from"`
	Work         string      `json:"work,omitempty"`
	About        string      `json:"about,omitempty"`
	To           string      `json:"to"`
	Audience     string      `json:"audience"`
	Message      string      `json:"message"`
	Time         int64       `json:"time"`
	Status       string      `json:"status"`
	Escalation   *Escalation `json:"escalation,omitempty"`
	Answer       *Answer     `json:"answer,omitempty"`
	OtherAnswers []Answer    `json:"otherAnswers"`
}

func (q *Question) concerns(work string) bool { return q.Work == work || q.About == work }

func (q *Question) decided() bool { return q.Answer != nil && q.Answer.By == "developer" }

type State struct {
	Project   string
	Work      []*Work
	Questions []*Question
	People    []Person
}

func (s *State) work(id string) *Work {
	if i := slices.IndexFunc(s.Work, func(w *Work) bool { return w.ID == id }); i >= 0 {
		return s.Work[i]
	}
	return nil
}

func (s *State) question(id string) *Question {
	if i := slices.IndexFunc(s.Questions, func(q *Question) bool { return q.ID == id }); i >= 0 {
		return s.Questions[i]
	}
	return nil
}
