package tests

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/version"
)

func (c *clone) ids() []string {
	c.t.Helper()
	tuples, err := c.Space.Tuples(c.t.Context())
	check(c.t, err)
	var ids []string
	for _, tuple := range tuples {
		ids = append(ids, tuple.ID)
	}
	return ids
}

func TestReplicasWrittenApartHoldTheSameTuples(t *testing.T) {
	h := newHub(t)
	ana, jules := h.team()
	all := []*clone{ana, jules, h.clone("Li Wei")}
	for _, c := range all {
		c.sync()
	}
	// Everyone writes several tuples before anyone shares, then all share at the same moment.
	each := func(run func(i int, c *clone)) {
		var group sync.WaitGroup
		for i, c := range all {
			group.Go(func() { run(i, c) })
		}
		group.Wait()
	}
	each(func(i int, c *clone) {
		for n := range 4 {
			if _, err := c.Space.Put(t.Context(), space.Tuple{Type: "plan", By: c.As(claude), Goal: fmt.Sprintf("Plan %d.%d", i, n), Touches: []string{"src"}}); err != nil {
				t.Error(err)
			}
		}
	})
	each(func(_ int, c *clone) {
		if result := c.Space.Sync(t.Context(), nil); !result.Synced {
			t.Error(result.Note)
		}
	})
	for _, c := range all {
		c.sync()
	}
	want := ana.ids()
	equal(t, len(want), 13)
	for _, c := range all {
		equal(t, c.ids(), want)
	}
}

func TestStateDependsOnTheSetNotItsOrder(t *testing.T) {
	ana, jules := newHub(t).team()
	theirs := ana.start("Send milliseconds", "retryAfter").Work.ID
	mine := jules.start("Countdown", "retryAfter").Work.ID
	q := jules.question(object{"work": mine, "about": theirs, "to": "ana", "message": "Keep seconds?"})
	ana.check(claude)
	must[*plans.QuestionResult](ana, claude, "escalate", object{"question": q, "message": "Your call"})
	must[*plans.QuestionResult](ana, "", "answer", object{"question": q, "message": "Yes"})
	ana.update(object{"work": theirs, "goal": "Document seconds"})
	tuples, err := ana.Space.Tuples(t.Context())
	check(t, err)
	want := plans.Fold(tuples)
	for range 50 {
		shuffled := append([]*space.Tuple{}, tuples...)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		equal(t, plans.Fold(shuffled), want)
	}
}

func TestSeveralLocalProcessesCanWriteAtOnce(t *testing.T) {
	ana, _ := newHub(t).team()
	var group sync.WaitGroup
	for i := range 6 {
		group.Go(func() {
			other, _, err := space.Open(t.Context(), ana.repo)
			if err == nil {
				_, err = other.Put(t.Context(), space.Tuple{Type: "plan", By: ana.As(claude), Goal: fmt.Sprint("Session ", i), Touches: []string{"a"}})
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	found, err := ana.Space.Read(t.Context(), map[string]any{"type": "plan"})
	check(t, err)
	equal(t, len(found), 6)
}

func TestTheProjectIsLeftAlone(t *testing.T) {
	h := newHub(t)
	ana, _ := h.team()
	check(t, os.WriteFile(filepath.Join(ana.repo, "staged.txt"), []byte("staged"), 0o644))
	check(t, os.WriteFile(filepath.Join(ana.repo, "loose.txt"), []byte("loose"), 0o644))
	git(t, ana.repo, "add", "staged.txt")
	status := git(t, ana.repo, "status", "--porcelain")
	ran := filepath.Join(ana.repo, ".git", "hook-ran")
	for _, hook := range []string{"pre-push", "reference-transaction", "post-index-change"} {
		script := "#!/bin/sh\ntouch \"$(git rev-parse --git-common-dir)/hook-ran\"\nexit 1\n"
		check(t, os.WriteFile(filepath.Join(ana.repo, ".git", "hooks", hook), []byte(script), 0o755))
	}
	equal(t, ana.start("Quiet", "a").Space.Synced, true)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a project hook ran")
	}
	equal(t, git(t, ana.repo, "status", "--porcelain"), status)
	equal(t, git(t, h.path, "for-each-ref", "--format=%(refname)"), space.Ref)
}

func TestForgedAndMalformedFilesAreIgnored(t *testing.T) {
	ana, jules := newHub(t).team()
	real := ana.start("Real", "a").Work.ID
	by := `"by":{"owner":"ana","name":"Ana","agent":null},"clock":9,"time":1`
	ana.record(`{"v":1,"type":"plan","goal":"Wrong name","touches":["a"],`+by+`}`, "abababababababab")
	ana.record(`{"v":1,"type":"plan","goal":5,"touches":"nope",` + by + `}`)
	ana.record("not json")
	ana.sync()
	work := jules.list(false)
	equal(t, len(work), 1)
	equal(t, work[0].ID, real)
}

func TestRecordsFromANewerVersionWarnOnce(t *testing.T) {
	ana, jules := newHub(t).team()
	equal(t, jules.start("Current", "a").Space.Outdated, "")
	put := func(raw string) {
		ana.record(raw)
		ana.sync()
	}
	by := `"by":{"owner":"ana","name":"Ana Torres","agent":"Claude"},"clock":20,"time":1`
	put(`{"v":1,"app":"0.3.9","type":"plan","goal":"Patch","touches":["b"],` + by + `}`)
	equal(t, jules.start("Still current", "a").Space.Outdated, "", "a patch release reads the same way")
	// Both a kind this version has never seen and a field whose type changed.
	put(`{"v":1,"app":"9.1.0","type":"vote","message":{"yes":true},` + by + `}`)
	warning := jules.start("Behind", "a").Space.Outdated
	for _, part := range []string{"Ana Torres uses Pandemonium 9.1.0", "runs " + version.Current, "pandemonium update"} {
		if !strings.Contains(warning, part) {
			t.Fatalf("%q is missing from %q", part, warning)
		}
	}
	found, err := jules.Space.Read(t.Context(), map[string]any{"type": "vote"})
	check(t, err)
	equal(t, found[0]["message"], any(map[string]any{"yes": true}), "nothing is lost")
	put(`{"v":2,"type":"plan",` + by + `}`)
	equal(t, len(jules.list(false)) > 0, true, "a future format does not break anything")
}
