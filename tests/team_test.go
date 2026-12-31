package tests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stochasticparty/pandemonium/internal/cli"
	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

// The test binary doubles as the program, so tests can start the real command line and MCP server.
func TestMain(m *testing.M) {
	if os.Getenv("PANDEMONIUM_TEST_RUN") != "" {
		cli.Main()
		os.Exit(0)
	}
	for _, name := range []string{"CLAUDECODE", "PANDEMONIUM_AGENT", "PANDEMONIUM_REPO", "EMAIL", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		os.Unsetenv(name)
	}
	os.Exit(m.Run())
}

type object = map[string]any

func filter[T any](values []T, keep func(T) bool) []T {
	return slices.DeleteFunc(slices.Clone(values), func(v T) bool { return !keep(v) })
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T any](t *testing.T, got, want T, about ...string) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("%s\n got %s\nwant %s", strings.Join(about, " "), a, b)
	}
}

func fails(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("expected an error containing %q, got %v", part, err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// hub is a shared bare repository. Every clone behaves like a separate machine.
type hub struct {
	t         *testing.T
	dir, path string
}

type clone struct {
	t    *testing.T
	hub  *hub
	repo string
	*workspace.Workspace
}

func newHub(t *testing.T) *hub {
	t.Parallel()
	dir := t.TempDir()
	h := &hub{t, dir, filepath.Join(dir, "hub.git")}
	git(t, dir, "init", "--quiet", "--bare", "--initial-branch=main", h.path)
	return h
}

func (h *hub) clone(name string, folder ...string) *clone {
	h.t.Helper()
	repo := filepath.Join(h.dir, strings.Join(append(folder, name)[:1], ""))
	git(h.t, h.dir, "clone", "--quiet", h.path, repo)
	git(h.t, repo, "config", "user.name", name)
	git(h.t, repo, "config", "user.email", "test@example.invalid")
	git(h.t, repo, "config", "pandemonium.id", strings.ToLower(strings.Fields(name)[0]))
	w, err := workspace.Open(h.t.Context(), repo)
	check(h.t, err)
	return &clone{h.t, h, repo, w}
}

func (h *hub) team() (ana, jules *clone) {
	ana = h.clone("Ana Torres")
	_, created, result, err := ana.Plans.Init(h.t.Context(), "Atlas")
	check(h.t, err)
	equal(h.t, []bool{created, result.Synced}, []bool{true, true})
	return ana, h.clone("Jules Chen")
}

func (c *clone) try(agent, name string, args object) (any, error) {
	raw, err := json.Marshal(args)
	check(c.t, err)
	return c.Execute(c.t.Context(), c.As(agent), name, raw)
}

func must[T any](c *clone, agent, name string, args object) T {
	c.t.Helper()
	result, err := c.try(agent, name, args)
	check(c.t, err)
	return result.(T)
}

const claude = "Claude"

func (c *clone) start(goal string, touches ...string) *plans.Report {
	c.t.Helper()
	return must[*plans.Report](c, claude, "start_work", object{"goal": goal, "touches": touches})
}

func (c *clone) update(args object) *plans.Report {
	c.t.Helper()
	return must[*plans.Report](c, claude, "update_work", args)
}

func (c *clone) question(args object) string {
	c.t.Helper()
	return must[*plans.QuestionResult](c, claude, "ask", args).ID
}

func (c *clone) check(agent string, seen ...string) *plans.Inbox {
	c.t.Helper()
	return must[*plans.Inbox](c, agent, "check_inbox", object{"seen": append([]string{}, seen...)})
}

func (c *clone) list(all bool) []plans.WorkView {
	c.t.Helper()
	return must[*plans.Listing](c, "", "list_work", object{"all": all}).Work
}

func (c *clone) status(id string) string {
	c.t.Helper()
	work := c.list(true)
	return work[slices.IndexFunc(work, func(w plans.WorkView) bool { return w.ID == id })].Status
}

func (c *clone) sync() {
	c.t.Helper()
	_, err := c.Plans.Sync(c.t.Context())
	check(c.t, err)
}

func (c *clone) offline() (reconnect func()) {
	git(c.t, c.repo, "remote", "set-url", "origin", filepath.Join(c.hub.dir, "missing.git"))
	return func() { git(c.t, c.repo, "remote", "set-url", "origin", c.hub.path) }
}

func (c *clone) commit(file, text string) string {
	c.t.Helper()
	path := filepath.Join(c.repo, file)
	check(c.t, os.MkdirAll(filepath.Dir(path), 0o755))
	check(c.t, os.WriteFile(path, []byte(text), 0o644))
	git(c.t, c.repo, "add", file)
	git(c.t, c.repo, "commit", "--quiet", "-m", "Change "+file)
	return git(c.t, c.repo, "rev-parse", "HEAD")
}

// record stores raw content as if another program had written it, using nothing but Git.
func (c *clone) record(raw string, name ...string) {
	c.t.Helper()
	file := filepath.Join(c.t.TempDir(), "tuple")
	check(c.t, os.WriteFile(file, []byte(raw), 0o644))
	sum := sha256.Sum256([]byte(raw))
	id := append(name, hex.EncodeToString(sum[:])[:16])[0]
	index := "GIT_INDEX_FILE=" + filepath.Join(c.t.TempDir(), "index")
	run := func(args ...string) string {
		c.t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = c.repo, append(os.Environ(), index)
		out, err := cmd.CombinedOutput()
		if err != nil {
			c.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("read-tree", space.Ref)
	run("update-index", "--add", "--cacheinfo", "100644,"+run("hash-object", "-w", "--no-filters", file)+",tuples/"+id[:2]+"/"+id+".json")
	run("update-ref", space.Ref, run("commit-tree", run("write-tree"), "-p", space.Ref, "-m", "Recorded"))
}

// command runs the program itself in this clone.
func (c *clone) command(env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(c.t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Dir = c.repo
	cmd.Env = append(append(os.Environ(), "PANDEMONIUM_TEST_RUN=1"), env...)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = errors.New(string(exit.Stderr))
	}
	return string(out), err
}
