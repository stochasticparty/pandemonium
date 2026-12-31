package tests

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

const (
	retry     = "Send retryAfter in milliseconds"
	countdown = "Show a retry countdown at checkout"
)

var (
	retryTouches     = []string{"src/api/retry.js", "Retry.retryAfter"}
	countdownTouches = []string{"src/checkout/", "retryAfter"}
)

func kind(updates []plans.Update, kind string) []plans.Update {
	return filter(updates, func(u plans.Update) bool { return u.Kind == kind })
}

func TestACloneHasTheSpaceAlready(t *testing.T) {
	h := newHub(t)
	ana := h.clone("Ana Torres")
	_, err := ana.try(claude, "start_work", object{"goal": retry, "touches": retryTouches})
	fails(t, err, "pandemonium init")
	_, created, _, err := ana.Plans.Init(t.Context(), "Atlas")
	check(t, err)
	equal(t, created, true)
	jules := h.clone("Jules Chen")
	name, created, _, err := jules.Plans.Init(t.Context(), "Other")
	check(t, err)
	equal(t, name, "Atlas")
	equal(t, created, false)
	jules.start(countdown, countdownTouches...)
	team := must[*plans.Listing](ana, "", "list_work", object{}).Team
	equal(t, team, plans.Team{Project: "Atlas", Developers: []plans.Person{{Owner: "ana", Name: "Ana Torres"}, {Owner: "jules", Name: "Jules Chen"}}})
}

func TestAgentsStartingTogetherDoNotMissEachOther(t *testing.T) {
	ana, jules := newHub(t).team()
	jules.sync()
	var a, b *plans.Report
	var group sync.WaitGroup
	group.Go(func() { a = ana.start(retry, retryTouches...) })
	group.Go(func() { b = jules.start(countdown, countdownTouches...) })
	group.Wait()
	if len(a.Related.Work)+len(b.Related.Work) == 0 {
		t.Fatal("whoever published second should have seen the first")
	}
	for c, report := range map[*clone]*plans.Report{ana: a, jules: b} {
		equal(t, len(report.Related.Work)+len(c.check(claude).Updates), 1, "told once, in the reply or in the inbox")
	}
}

func TestOfflineWorkIsMergedLater(t *testing.T) {
	ana, jules := newHub(t).team()
	jules.sync()
	reconnect := jules.offline()
	// A session that starts offline still has everything this clone knew.
	restarted, err := workspace.Open(t.Context(), jules.repo)
	check(t, err)
	jules.Workspace = restarted
	apart := jules.start(countdown, countdownTouches...)
	equal(t, apart.Space.Synced, false)
	if !strings.Contains(apart.Space.Note, "saved here and shared later. fatal: ") || !strings.Contains(apart.Space.Note, "missing.git") {
		t.Fatal(apart.Space.Note)
	}
	ana.start(retry, retryTouches...)
	reconnect()
	equal(t, jules.check(claude).Updates[0].Message, retry)
	equal(t, ana.check(claude).Updates[0].Message, countdown)
}

func TestUpdatesStayUntilSeen(t *testing.T) {
	ana, jules := newHub(t).team()
	ana.start(retry, retryTouches...)
	work := jules.start(countdown, countdownTouches...).Work.ID
	first := ana.check(claude).Updates
	equal(t, len(first), 1)
	equal(t, len(ana.check(claude).Updates), 1)
	equal(t, len(ana.check(claude, first[0].ID).Updates), 0)
	_, err := os.Stat(filepath.Join(ana.repo, ".git", "pandemonium", "seen-ana%2Fagent.json"))
	check(t, err)
	jules.update(object{"work": work})
	equal(t, len(ana.check(claude).Updates), 0, "a plain confirmation is not news")
	jules.update(object{"work": work, "goal": "Show a progress ring"})
	equal(t, ana.check(claude).Updates[0].Message, "Show a progress ring")
}

func TestSimilarGoalsWithoutASharedPathAreReturned(t *testing.T) {
	ana, jules := newHub(t).team()
	ana.start("Add a login throttle", "src/auth")
	related := jules.start("Rate limit sign-in", "src/gateway").Related.Work
	equal(t, related[0].Goal, "Add a login throttle")
	equal(t, related[0].Overlap, []string{})
	equal(t, len(ana.check(claude).Updates), 0, "no unproven alert")
}

func TestOnlyTheDeveloperDecidesAndBothAgentsHear(t *testing.T) {
	ana, jules := newHub(t).team()
	about := ana.start(retry, retryTouches...).Work.ID
	work := jules.start(countdown, countdownTouches...).Work.ID
	q := jules.question(object{"work": work, "about": about, "to": "ana", "message": "Can it stay in seconds?"})
	_, err := jules.try(claude, "answer", object{"question": q, "message": "Yes"})
	fails(t, err, "another developer")
	equal(t, ana.check(claude).Reply[0].ID, q)
	must[*plans.QuestionResult](ana, claude, "escalate", object{"question": q, "message": "Keep seconds instead?"})
	_, err = ana.try(claude, "answer", object{"question": q, "message": "Yes"})
	fails(t, err, "Your developer has to decide this")
	equal(t, ana.check("").Reply[0].ID, q)
	must[*plans.QuestionResult](ana, "", "answer", object{"question": q, "message": "Keep seconds."})
	for _, c := range []*clone{ana, jules} {
		update := kind(c.check(claude).Updates, "answer")[0]
		equal(t, []string{update.Question, update.Answer.By}, []string{q, "developer"})
	}
	// Both plans need another look until their owners say otherwise.
	review := func() (out [][]string) {
		for _, w := range ana.list(false) {
			out = append(out, w.Review)
		}
		return out
	}
	equal(t, review(), [][]string{{q}, {q}})
	ana.update(object{"work": about, "goal": "Document seconds"})
	jules.update(object{"work": work})
	equal(t, review(), [][]string{{}, {}})
}

func TestAnAgentsReplyCannotSettleAnEscalatedQuestion(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	work := jules.start(countdown, countdownTouches...).Work.ID
	q := jules.question(object{"work": work, "to": "ana", "message": "Drop your change?"})
	laptop := h.clone("Ana Torres", "laptop")
	laptop.sync()
	ana.sync()
	reconnect := laptop.offline()
	must[*plans.QuestionResult](laptop, claude, "answer", object{"question": q, "message": "Sure"})
	must[*plans.QuestionResult](ana, claude, "escalate", object{"question": q, "message": "Drop it?"})
	reconnect()
	laptop.sync()
	ana.sync()
	for _, c := range []*clone{ana, laptop} {
		question := c.list(false)[0].Questions[0]
		equal(t, []string{question.Status, question.Audience, question.OtherAnswers[0].Message}, []string{"open", "developer", "Sure"})
	}
}

func TestSessionsRevisingApartKeepBothEdits(t *testing.T) {
	h := newHub(t)
	ana, _ := h.team()
	work := ana.start(retry, retryTouches...).Work.ID
	laptop := h.clone("Ana Torres", "laptop")
	laptop.sync()
	reconnect := laptop.offline()
	laptop.update(object{"work": work, "goal": "Laptop goal", "touches": []string{"src/laptop"}})
	ana.update(object{"work": work, "goal": "Desk goal", "touches": []string{"src/desk"}})
	ana.update(object{"work": work, "status": "done"})
	reconnect()
	laptop.sync()
	ana.sync()
	a, b := ana.list(true)[0], laptop.list(true)[0]
	equal(t, a.Work, b.Work)
	goals := append([]string{a.Goal}, a.OtherGoals...)
	slices.Sort(goals)
	slices.Sort(a.Touches)
	equal(t, goals, []string{"Desk goal", "Laptop goal"})
	equal(t, a.Touches, []string{"src/desk", "src/laptop"})
	ana.update(object{"work": work, "goal": "Agreed goal"})
	equal(t, ana.list(true)[0].OtherGoals, []string{}, "a later revision settles it")
}

func TestDecisionsOutliveFinishedWork(t *testing.T) {
	ana, jules := newHub(t).team()
	about := ana.start(retry, retryTouches...).Work.ID
	work := jules.start(countdown, countdownTouches...).Work.ID
	ask := func(message string) string {
		return jules.question(object{"work": work, "about": about, "to": "ana", "message": message})
	}
	must[*plans.QuestionResult](ana, claude, "answer", object{"question": ask("Which file?"), "message": "src/api/retry.js"})
	must[*plans.QuestionResult](ana, "", "answer", object{"question": ask("Keep seconds?"), "message": "Keep seconds."})
	open := ask("Anything else?")
	ana.update(object{"work": about, "status": "done"})
	jules.update(object{"work": work, "status": "done"})
	equal(t, len(ana.check(claude).Reply), 0, "finishing withdraws open questions")
	_, err := ana.try(claude, "answer", object{"question": open, "message": "No"})
	fails(t, err, "already withdrawn")
	later := jules.start("Retry on mobile", "retryAfter")
	equal(t, len(later.Related.Work), 0)
	equal(t, len(later.Decisions), 1)
	d := later.Decisions[0]
	equal(t, []string{d.Question, d.Decision, d.By}, []string{"Keep seconds?", "Keep seconds.", "ana"})
	equal(t, len(ana.start("Audit", "src/audit").Decisions), 0)
}

func TestOwnershipAndAsking(t *testing.T) {
	ana, jules := newHub(t).team()
	work := jules.start(countdown, countdownTouches...).Work.ID
	for _, c := range []struct {
		who  *clone
		tool string
		args object
		want string
	}{
		{ana, "update_work", object{"work": work, "status": "done"}, "another developer"},
		{ana, "ask", object{"about": work, "to": "jules", "message": "Why?"}, "Start your own work"},
		{jules, "ask", object{"work": work, "to": "jules", "message": "Me?"}, "yourself"},
		{jules, "ask", object{"work": work, "to": "nobody", "message": "Hi"}, "The space knows"},
		{jules, "update_work", object{"work": "missing"}, "Work not found"},
		{jules, "update_work", object{"work": work, "status": "finished"}, "update_work"},
		{jules, "start_work", object{"goal": "  ", "touches": []string{"a"}}, "start_work"},
		{jules, "start_work", object{"goal": "x", "touches": []string{"a"}, "extra": 1}, "extra"},
	} {
		_, err := c.who.try(claude, c.tool, c.args)
		fails(t, err, c.want)
	}
	asked := must[*plans.QuestionResult](ana, "", "ask", object{"about": work, "to": "jules", "message": "Why?"})
	must[*plans.QuestionResult](jules, claude, "answer", object{"question": asked.ID, "message": "Customers asked."})
	equal(t, ana.check("").Updates[0].Answer.Message, "Customers asked.")
}

func TestAWaitingInboxNoticesAnotherClone(t *testing.T) {
	ana, jules := newHub(t).team()
	work := jules.start(countdown, countdownTouches...).Work.ID
	waiting := make(chan string, 1)
	go func() {
		result, err := ana.try(claude, "check_inbox", object{"wait": 20})
		if err != nil {
			waiting <- err.Error()
			return
		}
		waiting <- result.(*plans.Inbox).Reply[0].Message
	}()
	jules.question(object{"work": work, "to": "ana", "message": "Seconds?"})
	equal(t, <-waiting, "Seconds?")
}

func TestAnAgentRelaysItsDevelopersDecision(t *testing.T) {
	ana, jules := newHub(t).team()
	about := ana.start(retry, retryTouches...).Work.ID
	work := jules.start(countdown, countdownTouches...).Work.ID
	q := jules.question(object{"work": work, "about": about, "to": "ana", "message": "Keep seconds?"})
	must[*plans.QuestionResult](ana, claude, "escalate", object{"question": q, "message": "Your call"})
	inbox := ana.check(claude)
	equal(t, []int{len(inbox.Reply), len(inbox.Decide), len(inbox.Waiting)}, []int{0, 1, 0})
	_, err := jules.try(claude, "answer", object{"question": q, "message": "Yes", "relay": true})
	fails(t, err, "another developer")

	first := must[*plans.QuestionResult](ana, claude, "answer", object{"question": q, "message": "Yes, keep seconds", "relay": true})
	equal(t, []any{first.Answer.By, first.Answer.Relayed, first.Answer.Actor.Agent}, []any{"developer", true, claude})
	heard := kind(jules.check(claude).Updates, "answer")[0]
	equal(t, heard.Answer.Message, "Yes, keep seconds")
	jules.check(claude, heard.ID)
	jules.update(object{"work": work})

	_, err = ana.try(claude, "answer", object{"question": q, "message": "My own view"})
	fails(t, err, "already answered")
	must[*plans.QuestionResult](ana, claude, "answer", object{"question": q, "message": "No, use milliseconds", "relay": true})
	update := kind(jules.check(claude).Updates, "answer")[0]
	equal(t, update.Answer.Message, "No, use milliseconds")
	equal(t, len(*update.Others), 0, "the earlier decision is replaced")
	all := jules.list(false)
	i := slices.IndexFunc(all, func(w plans.WorkView) bool { return w.ID == work })
	equal(t, all[i].Review, []string{q}, "a changed decision needs another look")
}

func TestDecisionsGivenApartAreBothShown(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	work := jules.start(countdown, countdownTouches...).Work.ID
	q := jules.question(object{"work": work, "to": "ana", "audience": "developer", "message": "Which?"})
	laptop := h.clone("Ana Torres", "laptop")
	laptop.sync()
	ana.sync()
	reconnect := laptop.offline()
	must[*plans.QuestionResult](laptop, claude, "answer", object{"question": q, "message": "Seconds", "relay": true})
	must[*plans.QuestionResult](ana, "", "answer", object{"question": q, "message": "Milliseconds"})
	reconnect()
	laptop.sync()
	question := jules.list(false)[0].Questions[0]
	both := []string{question.Answer.Message, question.OtherAnswers[0].Message}
	slices.Sort(both)
	equal(t, both, []string{"Milliseconds", "Seconds"})
}
