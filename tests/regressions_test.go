package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

// session opens the same clone again, like another agent session does.
func (c *clone) session() *clone {
	c.t.Helper()
	w, err := workspace.Open(c.t.Context(), c.repo)
	check(c.t, err)
	return &clone{c.t, c.hub, c.repo, w}
}

func (c *clone) done(work string) {
	c.t.Helper()
	c.update(object{"work": work, "status": "done"})
}

func TestAStaleCloneDoesNotReplaceTheFinishedCommit(t *testing.T) {
	h, ana, desk := project(t)
	desk.git("switch", "--quiet", "-c", feature)
	desk.commit("countdown.js", "old\n")
	desk.git("push", "--quiet", "origin", feature)
	laptop := h.clone("Jules Chen", "laptop")
	laptop.git("switch", "--quiet", feature)
	// The first part lands. The desk then finishes more, and has not pushed it yet.
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--squash", "origin/"+feature)
	ana.git("commit", "--quiet", "-m", "Squash")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	work := desk.plan()
	desk.commit("countdown.js", "new\n")
	desk.done(work)
	laptop.sync()
	equal(t, ana.status(work), "unmerged")
	desk.git("push", "--quiet", "origin", feature)
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--squash", "--strategy-option", "theirs", "origin/"+feature)
	ana.git("commit", "--quiet", "-m", "Squash again")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	laptop.sync()
	desk.sync()
	equal(t, ana.status(work), "merged")
}

func TestLaterCommitsCountOnFirstContact(t *testing.T) {
	h, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	work := jules.plan()
	first := jules.commit("countdown.js", "one\n")
	jules.done(work)
	jules.git("push", "--quiet", "origin", feature, first+":refs/heads/main")
	ana.git("fetch", "--quiet")
	ana.git("switch", "--quiet", feature)
	ana.commit("countdown.js", "two\n")
	ana.git("push", "--quiet", "origin", feature)
	equal(t, h.clone("Li Wei").status(work), "unmerged")
}

func TestCorrectingTheBranchOfFinishedWork(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", "landed")
	work := jules.plan()
	jules.commit("a.js", "a\n")
	jules.git("push", "--quiet", "origin", "landed")
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--no-ff", "-m", "Merge", "origin/landed")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	jules.git("switch", "--quiet", "-c", feature)
	jules.commit("countdown.js", "tick\n")
	jules.done(work)
	equal(t, jules.status(work), "merged")
	jules.update(object{"work": work, "branch": feature})
	equal(t, ana.status(work), "unmerged")
	jules.git("push", "--quiet", "origin", feature)
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--no-ff", "-m", "Merge", "origin/"+feature)
	ana.git("push", "--quiet", "origin", "HEAD:main")
	equal(t, jules.status(work), "merged")
}

func TestReusingAMergedBranchIsNotMerged(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", "side")
	jules.commitAt("side.js", "side\n", time.Now().Add(-time.Hour))
	jules.git("push", "--quiet", "origin", "side")
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--no-ff", "-m", "Merge side", "origin/side")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	work := jules.plan()
	jules.done(work)
	equal(t, jules.status(work), "unmerged", "nothing was committed for this plan yet")
	jules.commit("side.js", "more\n")
	equal(t, jules.status(work), "unmerged")
}

func (c *clone) commitAt(file, text string, when time.Time) {
	c.t.Helper()
	c.commit(file, text)
	at := fmt.Sprintf("%d +0000", when.Unix())
	c.git("-c", "alias.at=!GIT_COMMITTER_DATE='"+at+"' git commit --quiet --amend --no-edit", "at")
}

func TestAnOldPushDoesNotStandInForRewrittenWork(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	work := jules.plan()
	jules.commitAt("countdown.js", "draft\n", time.Now().Add(-time.Minute))
	jules.git("push", "--quiet", "origin", feature)
	jules.git("reset", "--quiet", "--hard", "HEAD~1")
	jules.commit("countdown.js", "final\n")
	jules.done(work)
	ana.git("pull", "--quiet", "origin", feature)
	ana.git("push", "--quiet", "origin", "HEAD:main")
	equal(t, ana.status(work), "unmerged")
	equal(t, jules.status(work), "unmerged")
}

func TestFinishedWorkWithoutALocalBranchIsTracked(t *testing.T) {
	h, _, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	work := jules.plan()
	jules.commit("countdown.js", "tick\n")
	jules.git("push", "--quiet", "origin", feature)
	laptop := h.clone("Jules Chen", "laptop")
	check(t, os.RemoveAll(jules.repo))
	laptop.done(work)
	laptop.git("push", "--quiet", "origin", "origin/"+feature+":main")
	equal(t, laptop.status(work), "merged")
}

func TestARenamedMainBranchStillClosesWork(t *testing.T) {
	h, ana, _ := project(t)
	git(t, h.path, "branch", "-m", "main", "trunk")
	ana.git("switch", "--quiet", "-c", "trunk")
	ana.git("remote", "set-head", "origin", "main") // What a clone remembers from before the rename.
	ana.Workspace = ana.session().Workspace
	work := ana.start("On the main branch", "a").Work.ID
	ana.commit("app.js", "two\n")
	ana.git("push", "--quiet", "origin", "trunk")
	ana.done(work)
	status := ana.status(work)
	equal(t, status == "merged" || status == "done", true, status)
}

func TestOnlyDecisionsTheAgentWasShownAreAcknowledged(t *testing.T) {
	ana, jules := newHub(t).team()
	work := jules.start(countdown, countdownTouches...).Work.ID
	q := jules.question(object{"work": work, "to": "ana", "audience": "developer", "message": "Which?"})
	must[*plans.QuestionResult](ana, "", "answer", object{"question": q, "message": "Seconds"})
	jules.list(false) // Jules looks in a terminal. The agent has not been told.
	report := jules.update(object{"work": work, "branch": "feature/x"})
	equal(t, report.Work.Review, []string{q})
	equal(t, jules.session().update(object{"work": work}).Work.Review, []string{}, "the last reply showed it")
}

func TestEverySessionHearsTheAnswerItAskedFor(t *testing.T) {
	ana, one := newHub(t).team()
	two := one.session()
	work := one.start(countdown, countdownTouches...).Work.ID
	q := one.question(object{"work": work, "to": "ana", "message": "Which?"})
	must[*plans.QuestionResult](ana, claude, "answer", object{"question": q, "message": "Seconds"})
	two.check(claude, two.check(claude).Updates[0].ID)
	equal(t, len(two.check(claude).Updates), 0)
	heard := one.check(claude).Updates
	equal(t, len(heard), 1)
	equal(t, len(one.check(claude, heard[0].ID).Updates), 0)
}

func TestStatusShowsQuestionsAboutClosedPlans(t *testing.T) {
	ana, jules := newHub(t).team()
	about := jules.start(countdown, countdownTouches...).Work.ID
	must[*plans.QuestionResult](ana, "", "ask", object{"about": about, "to": "jules", "audience": "developer", "message": "Why drop it?"})
	jules.update(object{"work": about, "status": "dropped"})
	out, err := jules.command(nil, "status")
	check(t, err)
	equal(t, strings.Contains(out, "1 needs you") && strings.Contains(out, "Why drop it?"), true, out)
}

func TestARunningSessionFollowsTheChosenRemote(t *testing.T) {
	ana, jules := newHub(t).team()
	fork := filepath.Join(ana.hub.dir, "fork.git")
	git(t, ana.hub.dir, "init", "--quiet", "--bare", fork)
	jules.sync()
	jules.git("remote", "add", "upstream", jules.hub.path)
	jules.git("remote", "set-url", "origin", fork)
	jules.start("To the fork", "a")
	jules.git("config", "pandemonium.remote", "upstream")
	jules.start("To the team", "a")
	equal(t, len(ana.list(false)), 2)
}

func TestPushingSomewhereElseIsNotSynced(t *testing.T) {
	ana, jules := newHub(t).team()
	fork := filepath.Join(ana.hub.dir, "fork.git")
	git(t, ana.hub.dir, "init", "--quiet", "--bare", fork)
	jules.git("remote", "set-url", "--push", "origin", fork)
	apart := jules.start("Only in the fork", "a").Space
	equal(t, apart.Synced, false)
	equal(t, strings.Contains(apart.Note, "pandemonium.remote"), true, apart.Note)
	// Two addresses for one repository are fine.
	jules.git("remote", "set-url", "--push", "origin", "file://"+filepath.ToSlash(jules.hub.path))
	equal(t, jules.start("For everyone", "a").Space.Synced, true)
	equal(t, len(ana.list(false)), 2)
}

func TestARefusedPushSaysWhy(t *testing.T) {
	h := newHub(t)
	ana, _ := h.team()
	git(t, h.path, "config", "receive.hideRefs", "refs/pandemonium")
	git(t, h.path, "config", "uploadpack.hideRefs", "refs/none")
	refused := ana.start("Refused", "a").Space
	equal(t, refused.Synced, false)
	equal(t, strings.Contains(refused.Note, "refused") && strings.Contains(refused.Note, "hidden ref"), true, refused.Note)
}

func TestAPartialCloneGetsTheRecordsAtOnce(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	git(t, h.path, "config", "uploadpack.allowFilter", "true")
	jules.git("remote", "set-url", "origin", "file://"+filepath.ToSlash(h.path))
	jules.git("config", "remote.origin.promisor", "true")
	jules.git("config", "remote.origin.partialCloneFilter", "blob:none")
	ana.start("Plan", "a")
	// Without this git would quietly fetch the missing records one by one.
	out, err := jules.command([]string{"GIT_NO_LAZY_FETCH=1"}, "status")
	check(t, err)
	equal(t, strings.Contains(out, "1 plan,"), true, out)
}

func TestOneRecordWithAHugeClockDoesNotStopEveryone(t *testing.T) {
	ana, jules := newHub(t).team()
	ana.record(`{"v":1,"type":"plan","goal":"Last","touches":["a"],"by":{"owner":"ana","name":"Ana","agent":null},"clock":9007199254740991,"time":1}`)
	ana.sync()
	work := jules.start("After it", "a").Work.ID
	jules.update(object{"work": work, "status": "dropped"})
	equal(t, ana.status(work), "dropped")
}

func TestAnUnwritableNoteDoesNotFailTheOperation(t *testing.T) {
	ana, jules := newHub(t).team()
	ana.start("Theirs", "a")
	check(t, os.WriteFile(filepath.Join(jules.repo, ".git", "pandemonium"), nil, 0o644))
	equal(t, len(jules.start("Mine", "a").Related.Work), 1)
}

func TestNoEmailIsNeeded(t *testing.T) {
	ana, _ := newHub(t).team()
	ana.git("config", "--unset", "user.email")
	home := t.TempDir()
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "GIT_CONFIG_NOSYSTEM=1"}
	_, err := ana.command(env, "start_work", `{"goal":"No email","touches":["a"]}`)
	check(t, err)
	equal(t, strings.Contains(ana.git("log", "-1", "--format=%ce", space.Ref), "invalid"), true)
}

func TestInitDoesNotCompeteWithASpaceItCannotSee(t *testing.T) {
	_, jules := newHub(t).team()
	reconnect := jules.offline()
	_, _, _, err := jules.Plans.Init(t.Context(), "Other")
	fails(t, err, "Try again once the remote can be reached")
	_, err = jules.try(claude, "list_work", object{})
	fails(t, err, "missing.git")
	reconnect()
	equal(t, must[*plans.Listing](jules, claude, "list_work", object{}).Team.Project, "Atlas")
}

func TestTheSharedRemoteCanBeAnAddress(t *testing.T) {
	ana, jules := newHub(t).team()
	jules.git("remote", "remove", "origin")
	jules.git("config", "pandemonium.remote", jules.hub.path)
	equal(t, jules.start("By address", "a").Space.Synced, true)
	equal(t, len(ana.list(false)), 1)
}

func TestUnpushedCommitsOnTheMainBranchAreNotMerged(t *testing.T) {
	h, ana, jules := project(t)
	git(t, h.path, "branch", "-m", "main", "trunk")
	jules.git("switch", "--quiet", "-c", "trunk")
	jules.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	jules.sync()
	jules.Workspace = jules.session().Workspace
	work := jules.start("On the main branch", "a").Work.ID
	jules.commitAt("mine.js", "one\n", time.Now().Add(-time.Minute))
	ana.commit("app.js", "two\n")
	ana.git("push", "--quiet", "origin", "HEAD:trunk")
	jules.done(work)
	equal(t, jules.status(work), "unmerged")
	jules.git("pull", "--quiet", "--rebase", "origin", "trunk")
	jules.git("push", "--quiet", "origin", "trunk")
	equal(t, jules.status(work), "merged")
}
