package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

func TestASubfolderIsTheSameSpace(t *testing.T) {
	ana, jules := newHub(t).team()
	folder := filepath.Join(jules.repo, "web", "app")
	check(t, os.MkdirAll(folder, 0o755))
	below := func() *clone {
		w, err := workspace.Open(t.Context(), folder)
		check(t, err)
		return &clone{t, jules.hub, jules.repo, w}
	}
	first := jules.start("First", "a").Work.ID
	name, created, _, err := below().Plans.Init(t.Context(), "Other")
	check(t, err)
	equal(t, name, "Atlas")
	equal(t, created, false)
	equal(t, below().Space.Folder(t.Context()) == jules.Space.Folder(t.Context()), true)

	// Both have something the other lacks, and the copies are combined from the subfolder.
	reconnect := jules.offline()
	second := below().start("Offline", "b").Work.ID
	reconnect()
	third := ana.start("Meanwhile", "c").Work.ID
	below().sync()
	for _, c := range []*clone{ana, jules, below()} {
		var ids []string
		for _, w := range c.list(false) {
			ids = append(ids, w.ID)
		}
		for _, id := range []string{first, second, third} {
			if !strings.Contains(strings.Join(ids, " "), id) {
				t.Fatalf("%s is missing from %v", id, ids)
			}
		}
	}
}

// wrapGit puts a script in front of git. It runs before the real one, which is $GIT.
func wrapGit(t *testing.T, script string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}
	real, err := exec.LookPath("git")
	check(t, err)
	dir := t.TempDir()
	check(t, os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\nexec \"$GIT\" \"$@\"\n"), 0o755))
	return []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "GIT=" + real, "WRAP=" + dir}
}

// Whichever git process fails, for example because the machine is out of memory, nothing already shared may be lost
// and nobody may be mistaken for someone else.
func TestAFailingGitNeverLosesRecords(t *testing.T) {
	const parts = 6
	for part := range parts {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			ana, jules := newHub(t).team()
			env := wrapGit(t, `echo x >>"$WRAP/calls"
if [ "$(wc -l <"$WRAP/calls")" -eq "$FAIL" ]; then echo "fatal: unable to create thread" >&2; exit 128; fi`)
			calls := filepath.Join(strings.TrimPrefix(env[2], "WRAP="), "calls")
			promised := 0
			for fail := part + 1; ; fail += parts {
				os.Remove(calls)
				jules.sync()
				reconnect := jules.offline()
				jules.start(fmt.Sprintf("Unshared %d", fail), "b")
				reconnect()
				ana.start(fmt.Sprintf("Ana %d", fail), "a")
				promised += 2
				_, err := jules.command(append(env, fmt.Sprintf("FAIL=%d", fail)), "start_work", `{"goal":"Under pressure","touches":["b"]}`)
				if err == nil {
					promised++
				} else if strings.Contains(err.Error(), "no intent space") || strings.Contains(err.Error(), "Set your name") {
					t.Errorf("failure %d gave the wrong explanation: %v", fail, err)
				}
				if git(t, jules.hub.path, "for-each-ref", space.Ref) == "" {
					t.Fatalf("failure %d deleted the shared space", fail)
				}
				jules.sync()
				held := ana.list(false)
				if len(held) < promised {
					t.Fatalf("failure %d lost records: %d of %d are left", fail, len(held), promised)
				}
				for _, w := range held {
					if w.Actor.Owner != "ana" && w.Actor.Owner != "jules" {
						t.Fatalf("failure %d recorded a plan as %s", fail, w.Actor.Owner)
					}
				}
				promised = len(held)
				used, _ := os.ReadFile(calls)
				if strings.Count(string(used), "x") < fail {
					break
				}
			}
		})
	}
}

func TestAHelperThatOutlivesGitIsNotAFailure(t *testing.T) {
	ana, _ := newHub(t).team()
	// Like an ssh connection that is kept open for the next command.
	env := wrapGit(t, `case "$*" in *ls-remote*) sleep 6 & esac`)
	out, err := ana.command(env, "status")
	check(t, err)
	equal(t, strings.Contains(out, "Could not reach"), false, out)
}

func TestARaceIsRetriedWhateverTheRemoteIsCalled(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	jules.sync()
	named := filepath.Join(h.dir, "permission-service.git")
	check(t, os.Rename(h.path, named))
	h.path = named
	for _, c := range []*clone{ana, jules} {
		c.git("remote", "set-url", "origin", named)
	}
	// Someone else publishes between this clone's look at the remote and its push, once.
	env := wrapGit(t, `case "$*" in *push*) if [ ! -e "$WRAP/raced" ]; then touch "$WRAP/raced"
  (cd "$OTHER" && "$GIT" push --quiet origin refs/pandemonium/space); fi; esac`)
	reconnect := ana.offline()
	ana.start("Published in between", "a")
	reconnect()
	out, err := jules.command(append(env, "OTHER="+ana.repo), "start_work", `{"goal":"Second","touches":["a"]}`)
	check(t, err)
	equal(t, strings.Contains(out, `"synced": true`) && strings.Contains(out, "Published in between"), true, out)
}

func TestInputThatOnlyLooksFilledInIsRefused(t *testing.T) {
	ana, _ := newHub(t).team()
	work := ana.start("Real", "a").Work.ID
	for tool, args := range map[string]object{
		"start_work":  {"goal": "\u00a0", "touches": []string{"a"}},
		"update_work": {"work": work, "goal": "\u2003"},
		"ask":         {"work": work, "to": "ana", "audience": "developer", "message": "\u00a0"},
	} {
		if _, err := ana.try(claude, tool, args); err == nil {
			t.Errorf("%s accepted a blank text", tool)
		}
	}
	equal(t, len(ana.list(true)), 1)
}

func TestARemoteAddedLaterIsUsed(t *testing.T) {
	h := newHub(t)
	ana := h.clone("Ana Torres")
	ana.git("remote", "remove", "origin")
	ana.sync()
	ana.git("remote", "add", "origin", h.path)
	_, _, result, err := ana.Plans.Init(t.Context(), "Atlas")
	check(t, err)
	equal(t, result.Synced, true)
}

func TestTheMainBranchIsNeverAWorkBranch(t *testing.T) {
	_, ana, _ := project(t)
	work := ana.start("Straight to main", "a").Work.ID
	equal(t, ana.update(object{"work": work, "branch": "main", "status": "done"}).Work.Status, "done")
	equal(t, must[*plans.Report](ana, claude, "start_work", object{"goal": "x", "touches": []string{"a"}, "branch": "main"}).Work.Branch, "")
}

func TestAnUnusualMainBranchIsRecognized(t *testing.T) {
	h := newHub(t)
	ana := h.clone("Ana Torres")
	ana.git("switch", "--quiet", "-c", "develop")
	ana.commit("app.js", "one\n")
	ana.git("push", "--quiet", "origin", "develop")
	git(t, h.path, "symbolic-ref", "HEAD", "refs/heads/develop")
	_, _, _, err := ana.Plans.Init(t.Context(), "Atlas")
	check(t, err)
	// A new session, in a repository that was not cloned and so never learned the remote's main branch.
	w, err := workspace.Open(t.Context(), ana.repo)
	check(t, err)
	ana.Workspace = w
	work := ana.start("On the main branch", "a").Work.ID
	ana.done(work)
	equal(t, len(ana.list(false)), 0)
}

func TestClosedWorkDoesNotPickUpAnotherBranch(t *testing.T) {
	_, ana, _ := project(t)
	work := ana.start("Straight to main", "a").Work.ID
	ana.update(object{"work": work, "status": "done"})
	ana.git("switch", "--quiet", "-c", feature)
	confirmed := ana.update(object{"work": work}).Work
	equal(t, []string{confirmed.Status, confirmed.Branch}, []string{"done", ""})
}

func TestATagWithTheBranchsNameIsNoProblem(t *testing.T) {
	_, ana, _ := project(t)
	ana.git("tag", feature)
	ana.git("switch", "--quiet", "-c", feature)
	equal(t, ana.start("Countdown", "a").Work.Branch, feature)
}

func TestADeveloperNamedLikeAnAgentGetsTheirOwnInbox(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	other := h.clone("Ana-agent")
	about := jules.start("Mine", "a").Work.ID
	must[*plans.QuestionResult](other, "", "ask", object{"about": about, "to": "jules", "message": "Why?"})
	equal(t, len(ana.check(claude).Waiting), 0, "someone else asked this")
}

func TestASpaceFromANewerVersionIsNotCreatedAgain(t *testing.T) {
	h := newHub(t)
	ana := h.clone("Ana Torres")
	ana.git("commit", "--quiet", "--allow-empty", "-m", "Empty")
	ana.git("update-ref", space.Ref, "HEAD")
	ana.record(`{"v":2,"app":"9.0.0","type":"space","by":{"owner":"jules","name":"Jules Chen","agent":null},"clock":1,"time":1}`)
	_, _, _, err := ana.Plans.Init(t.Context(), "Atlas")
	fails(t, err, "pandemonium update")
	_, err = ana.try(claude, "list_work", object{})
	fails(t, err, "pandemonium update")
}

func TestOpeningExplainsWhatIsWrong(t *testing.T) {
	_, err := workspace.Open(t.Context(), t.TempDir())
	fails(t, err, "inside a Git repository")
	repo := filepath.Join(t.TempDir(), "repo")
	git(t, "", "init", "--quiet", repo)
	check(t, os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[core\n"), 0o644))
	_, err = workspace.Open(t.Context(), repo)
	fails(t, err, "bad config")
}

func TestAnOldGitIsRefused(t *testing.T) {
	ana, _ := newHub(t).team()
	// Before 2.31, rev-parse repeats options it does not know.
	env := wrapGit(t, `case "$*" in *--path-format*) echo "--path-format=absolute"; echo .git; exit 0; esac`)
	_, err := ana.command(env, "status")
	fails(t, err, "Git 2.31")
}
