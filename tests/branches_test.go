package tests

import (
	"slices"
	"testing"

	"github.com/stochasticparty/pandemonium/internal/plans"
)

const feature = "feature/countdown"

// project gives Ana and Jules a shared repository with one commit on main.
func project(t *testing.T) (h *hub, ana, jules *clone) {
	h = newHub(t)
	ana, jules = h.team()
	ana.commit("app.js", "one\n")
	git(t, ana.repo, "push", "--quiet", "-u", "origin", "HEAD:main")
	git(t, jules.repo, "pull", "--quiet", "origin", "main")
	return h, ana, jules
}

func (c *clone) plan() string {
	c.t.Helper()
	return c.start("Show a countdown", "src/checkout").Work.ID
}

func (c *clone) git(args ...string) string {
	c.t.Helper()
	return git(c.t, c.repo, args...)
}

func TestTheBranchIsRecorded(t *testing.T) {
	_, ana, jules := project(t)
	early := jules.start("Show a countdown", "src/checkout").Work
	equal(t, early.Branch, "", "main is not a work branch")
	jules.git("switch", "--quiet", "-c", feature)
	equal(t, jules.update(object{"work": early.ID}).Work.Branch, feature)
	jules.git("switch", "--quiet", "-c", "other")
	equal(t, jules.update(object{"work": early.ID}).Work.Branch, feature, "kept")
	equal(t, jules.start("Show a countdown", "src/checkout").Work.Branch, "other")
	related := ana.start("Restyle", "src/checkout").Related.Work
	i := slices.IndexFunc(related, func(w plans.WorkView) bool { return w.ID == early.ID })
	equal(t, related[i].Branch, feature)
}

func TestFinishedWorkStaysVisibleUntilMerged(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	id := jules.plan()
	jules.commit("countdown.js", "tick\n")
	equal(t, jules.update(object{"work": id, "status": "done"}).Work.Status, "unmerged")
	seen := ana.start("Restyle checkout", "src/checkout").Related.Work
	equal(t, []string{seen[0].Status, seen[0].Branch}, []string{"unmerged", feature})
	jules.git("push", "--quiet", "origin", feature)
	equal(t, ana.status(id), "unmerged", "pushed is not merged")

	// Ana merges and deletes the branch. Her clone reports it before Jules runs anything.
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--no-ff", "-m", "Merge countdown", "origin/"+feature)
	ana.git("push", "--quiet", "origin", "HEAD:main", ":"+feature)
	equal(t, ana.status(id), "merged")
	found, err := jules.Space.Read(t.Context(), map[string]any{"type": "merged"})
	check(t, err)
	equal(t, len(found), 0)
	equal(t, jules.status(id), "merged")
	equal(t, len(jules.start("Next", "src/checkout").Yours), 0)
}

func TestSquashMergesAreRecognized(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	id := jules.plan()
	jules.commit("countdown.js", "tick\n")
	jules.commit("countdown.js", "tick\ntock\n")
	jules.update(object{"work": id, "status": "done"})
	jules.git("push", "--quiet", "origin", feature)
	ana.git("fetch", "--quiet")
	ana.git("merge", "--quiet", "--squash", "origin/"+feature)
	ana.git("commit", "--quiet", "-m", "Countdown (#1)")
	ana.commit("app.js", "two\n")
	ana.git("push", "--quiet", "origin", "HEAD:main", ":"+feature)
	tracking := jules.git("for-each-ref", "refs/remotes", "refs/heads")
	equal(t, jules.status(id), "merged")
	equal(t, jules.git("for-each-ref", "refs/remotes", "refs/heads"), tracking, "origin/main was not moved")
}

func TestDoneBeforeCommittingIsNotMerged(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	id := jules.plan()
	jules.update(object{"work": id, "status": "done"})
	equal(t, jules.status(id), "unmerged", "the branch has no commits of its own")
	ana.commit("app.js", "two\n")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	equal(t, jules.status(id), "unmerged")
	jules.commit("countdown.js", "tick\n")
	equal(t, jules.status(id), "unmerged")
	jules.git("fetch", "--quiet")
	jules.git("rebase", "--quiet", "origin/main")
	jules.git("push", "--quiet", "origin", "HEAD:main")
	equal(t, jules.status(id), "merged")
}

func TestLaterCommitsMustLandToo(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	id := jules.plan()
	first := jules.commit("countdown.js", "tick\n")
	jules.update(object{"work": id, "status": "done"})
	jules.git("push", "--quiet", "origin", feature, first+":refs/heads/main")
	ana.git("fetch", "--quiet")
	ana.git("switch", "--quiet", feature)
	ana.commit("countdown.js", "tick\ntock\n")
	ana.git("push", "--quiet", "origin", feature)
	equal(t, jules.status(id), "unmerged")
	ana.git("push", "--quiet", "origin", feature+":main")
	equal(t, jules.status(id), "merged")
}

func TestReopeningDroppingAndBranchlessWork(t *testing.T) {
	_, ana, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	work := jules.plan()
	jules.commit("countdown.js", "tick\n")
	jules.update(object{"work": work, "status": "done"})
	jules.git("push", "--quiet", "origin", "HEAD:main")
	equal(t, jules.status(work), "merged")
	jules.update(object{"work": work, "status": "active"})
	jules.commit("countdown.js", "again\n")
	jules.update(object{"work": work, "status": "done"})
	equal(t, ana.status(work), "unmerged", "the earlier merge does not count")
	jules.update(object{"work": work, "status": "dropped"})
	equal(t, len(ana.list(false)), 0)

	direct := ana.plan()
	closed := ana.update(object{"work": direct, "status": "done"})
	equal(t, closed.Work.Status, "done")
	equal(t, closed.Note != "", true)
	fixed := ana.update(object{"work": direct, "branch": "late"}).Work
	equal(t, []string{fixed.Status, fixed.Branch}, []string{"unmerged", "late"})
}

func TestACloneWithoutTheFinishedCommitDoesNotReplaceIt(t *testing.T) {
	h, _, jules := project(t)
	jules.git("switch", "--quiet", "-c", feature)
	work := jules.plan()
	laptop := h.clone("Jules Chen", "laptop")
	laptop.git("switch", "--quiet", "-c", feature, "origin/main")
	jules.commit("countdown.js", "desk\n")
	laptop.commit("countdown.js", "laptop\n")
	jules.update(object{"work": work, "status": "done"})
	for range 3 {
		laptop.sync()
		jules.sync()
	}
	found, err := jules.Space.Read(t.Context(), map[string]any{"type": "tip"})
	check(t, err)
	equal(t, len(found), 1)
}

func TestDoneAfterTheMergeIsRecognized(t *testing.T) {
	for _, how := range []string{"--no-ff", "--squash"} {
		t.Run(how, func(t *testing.T) {
			_, _, jules := project(t)
			jules.git("switch", "--quiet", "-c", feature)
			work := jules.plan()
			jules.commit("countdown.js", "tick\n")
			jules.commit("countdown.js", "tick\ntock\n")
			jules.git("switch", "--quiet", "main")
			jules.git("merge", "--quiet", how, feature)
			if how == "--squash" {
				jules.git("commit", "--quiet", "-m", "Squash")
			}
			jules.git("push", "--quiet", "origin", "HEAD:main")
			jules.update(object{"work": work, "status": "done"})
			equal(t, jules.status(work), "merged")
			equal(t, jules.update(object{"work": work, "status": "done"}).Work.Status, "merged", "said twice")
		})
	}
}
