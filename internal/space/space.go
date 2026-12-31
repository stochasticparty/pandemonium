// Package space keeps a set of immutable tuples in Git and shares it through the team's remote.
package space

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stochasticparty/pandemonium/internal/version"
)

// Ref is where the tuples live, in every clone and on the remote.
const Ref = "refs/pandemonium/space"

var (
	tupleFile = regexp.MustCompile(`^tuples/[0-9a-f]{2}/([0-9a-f]{16})\.json$`)
	treeEntry = regexp.MustCompile(`^100644 blob ([0-9a-f]+)\t(.+)$`)
	// Only what git says itself counts. The URL it repeats can contain any of these words.
	raced       = regexp.MustCompile(`(?im)^ ! \[rejected\]|cannot lock ref|failed to (?:update|lock) ref|reference already exists|incorrect old value`)
	refused     = regexp.MustCompile(`(?m)^ ! \[remote rejected\] `)
	explanation = regexp.MustCompile(`(?m)^(?:ssh|fatal|error|remote|ERROR): .+$|^ ! \[remote rejected\] .+$`)
	credentials = regexp.MustCompile(`//[^/@\s]+@`)
)

// Space is a tuple space replicated through Git. Tuples are immutable files named by their content, so the set
// only grows and merging two replicas is their union (a grow-only set CRDT). There is no destructive take.
// Nothing here touches the project's branches, index or working tree.
type Space struct {
	repo          string
	remote        string
	defaultBranch string
	heads         map[string]string
	elsewhere     bool

	cache  map[string]*Tuple
	loaded string
	all    []*Tuple
}

// SyncResult says whether the team can see this replica and the other way around.
type SyncResult struct {
	Synced   bool   `json:"synced"`
	Note     string `json:"note,omitempty"`
	Outdated string `json:"outdated,omitempty"`
	// Unreachable is why the remote could not be used, for when there is nothing here to fall back on.
	Unreachable string `json:"-"`
}

type entry struct{ oid, name, id string }

// Open finds the space of the repository at dir, and the folder for what is private to this clone.
func Open(ctx context.Context, dir string) (space *Space, private string, err error) {
	space = &Space{repo: dir, heads: map[string]string{}, cache: map[string]*Tuple{}}
	root, err := space.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	var failure *gitError
	if errors.As(err, &failure) {
		if strings.Contains(failure.stderr, "not a git repository") {
			return nil, "", errors.New("Run this inside a Git repository")
		}
		return nil, "", errors.New("Git cannot use this repository. " + explain(err))
	}
	// An older rev-parse repeats the option instead of refusing it.
	if strings.HasPrefix(root, "--path-format") {
		return nil, "", errors.New("Pandemonium needs Git 2.31 or newer")
	}
	return space, filepath.Join(root, "pandemonium"), err
}

// head is nothing only when this clone has no space. Taking a failure for that could delete the team's copy.
func (s *Space) head(ctx context.Context) (string, error) {
	return s.ask(ctx, "rev-parse", "--verify", "--quiet", Ref)
}

func (s *Space) entries(ctx context.Context, commit string) ([]entry, error) {
	out, err := s.run(ctx, gitInput{}, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	var entries []entry
	for line := range strings.SplitSeq(string(out), "\x00") {
		if blob := treeEntry.FindStringSubmatch(line); blob != nil {
			if name := tupleFile.FindStringSubmatch(blob[2]); name != nil {
				entries = append(entries, entry{blob[1], blob[2], name[1]})
			}
		}
	}
	return entries, nil
}

// Folder is the top of the working tree.
func (s *Space) Folder(ctx context.Context) string {
	top, _ := s.git(ctx, "rev-parse", "--show-toplevel")
	return cmp.Or(top, s.repo)
}

// Loaded names the set that Tuples returned last. The same name means the same set.
func (s *Space) Loaded() string { return s.loaded }

// Tuples returns everything this replica holds, in clock order.
func (s *Space) Tuples(ctx context.Context) ([]*Tuple, error) {
	head, err := s.head(ctx)
	if err != nil {
		return nil, err
	}
	if head == s.loaded {
		return s.all, ctx.Err()
	}
	if head == "" {
		s.loaded, s.all = "", nil
		return nil, ctx.Err()
	}
	entries, err := s.entries(ctx, head)
	if err != nil {
		return nil, err
	}
	var fresh []entry
	var wanted bytes.Buffer
	for _, e := range entries {
		if _, known := s.cache[e.id]; !known {
			fresh = append(fresh, e)
			fmt.Fprintln(&wanted, e.oid)
		}
	}
	if len(fresh) > 0 {
		out, err := s.run(ctx, gitInput{stdin: wanted.Bytes()}, "cat-file", "--batch")
		if err != nil {
			return nil, err
		}
		reader := bytes.NewBuffer(out)
		for _, e := range fresh {
			header, err := reader.ReadString('\n')
			if err != nil {
				return nil, err
			}
			fields := strings.Fields(header)
			size, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return nil, fmt.Errorf("could not read %s: %s", e.name, strings.TrimSpace(header))
			}
			raw := make([]byte, size)
			if _, err := io.ReadFull(reader, raw); err != nil {
				return nil, err
			}
			reader.Next(1)
			s.cache[e.id] = parseTuple(e.id, raw)
		}
	}
	all := make([]*Tuple, 0, len(entries))
	for _, e := range entries {
		if tuple := s.cache[e.id]; tuple != nil {
			all = append(all, tuple)
		}
	}
	slices.SortFunc(all, ByClock)
	s.loaded, s.all = head, all
	return all, nil
}

// Read is Linda's rd: every tuple whose fields equal the pattern's. It never removes anything.
func (s *Space) Read(ctx context.Context, pattern map[string]any) ([]map[string]any, error) {
	tuples, err := s.Tuples(ctx)
	if err != nil {
		return nil, err
	}
	found := []map[string]any{}
	for _, tuple := range tuples {
		var fields map[string]any
		if json.Unmarshal(tuple.raw, &fields) != nil {
			continue
		}
		fields["id"] = tuple.ID
		matches := true
		for key, value := range pattern {
			matches = matches && reflect.DeepEqual(fields[key], value)
		}
		if matches {
			found = append(found, fields)
		}
	}
	return found, nil
}

// Put is Linda's out. The tuple is durable locally as soon as this returns. Sync shares it.
func (s *Space) Put(ctx context.Context, tuple Tuple) (*Tuple, error) {
	known, err := s.Tuples(ctx)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 6)
	rand.Read(nonce)
	tuple.V, tuple.App, tuple.Time, tuple.Nonce = Format, version.Current, time.Now().UnixMilli(), hex.EncodeToString(nonce)
	tuple.Clock = 1
	if len(known) > 0 {
		tuple.Clock = min(known[len(known)-1].Clock+1, maxClock)
	}
	raw, err := tuple.encode()
	if err != nil {
		return nil, err
	}
	// Nobody would accept anything else, including this clone.
	id := tupleID(raw)
	stored := parseTuple(id, raw)
	if stored == nil || !stored.Valid() {
		return nil, errors.New("This cannot be recorded, because a text is blank or too long")
	}
	oid, err := s.run(ctx, gitInput{stdin: raw}, "hash-object", "-w", "--stdin")
	if err != nil {
		return nil, err
	}
	added := entry{strings.TrimSpace(string(oid)), fmt.Sprintf("tuples/%s/%s.json", id[:2], id), id}
	if err := s.commit(ctx, []entry{added}, "", tuple.Type+" by "+tuple.By.label()); err != nil {
		return nil, err
	}
	return stored, nil
}

// commit adds entries on top of whatever the ref holds now. Another local process may move it, so compare and swap.
func (s *Space) commit(ctx context.Context, entries []entry, parent, message string) error {
	dir, err := os.MkdirTemp("", "pandemonium-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	var lines bytes.Buffer
	for _, e := range entries {
		fmt.Fprintf(&lines, "100644 %s\t%s\n", e.oid, e.name)
	}
	for attempt := 0; ; attempt++ {
		head, err := s.head(ctx)
		if err != nil {
			return err
		}
		base := head
		if base == "" {
			base = "--empty"
		}
		if _, err := s.run(ctx, gitInput{env: env}, "read-tree", base); err != nil {
			return err
		}
		if _, err := s.run(ctx, gitInput{lines.Bytes(), env}, "update-index", "--add", "--index-info"); err != nil {
			return err
		}
		tree, err := s.run(ctx, gitInput{env: env}, "write-tree")
		if err != nil {
			return err
		}
		args := []string{"commit-tree", strings.TrimSpace(string(tree)), "-m", message}
		for _, p := range []string{head, parent} {
			if p != "" {
				args = append(args, "-p", p)
			}
		}
		commit, err := s.git(ctx, args...)
		if err != nil {
			return err
		}
		if _, err = s.git(ctx, "update-ref", Ref, commit, head); err == nil {
			return nil
		}
		if attempt > 20 || ctx.Err() != nil {
			return err
		}
		pause(ctx, 40*time.Millisecond)
	}
}

// pause waits a random time up to the limit, so that competing writers spread out.
func pause(ctx context.Context, limit time.Duration) {
	select {
	case <-time.After(mathrand.N(limit)):
	case <-ctx.Done():
	}
}

func (s *Space) merge(ctx context.Context, theirs string) error {
	ours, err := s.head(ctx)
	if err != nil {
		return err
	}
	if ours == theirs || (ours != "" && s.Ancestor(ctx, theirs, ours)) {
		return nil
	}
	if ours == "" || s.Ancestor(ctx, ours, theirs) {
		if s.ok(ctx, "update-ref", Ref, theirs, ours) {
			return nil
		}
	}
	entries, err := s.entries(ctx, theirs)
	if err != nil {
		return err
	}
	return s.commit(ctx, entries, theirs, "Combine replicas")
}

// Sync exchanges tuples with the team's remote. A refused push means someone else published first, so take the
// union and try again. Whoever publishes second has therefore seen the first.
func (s *Space) Sync(ctx context.Context, branches []string) SyncResult {
	// A session can run for days, and the developer may choose another remote meanwhile.
	s.remote, s.elsewhere = "", false
	remote, err := s.Remote(ctx)
	if err != nil {
		return SyncResult{Note: "Could not read the Git configuration. " + explain(err), Unreachable: explain(err)}
	}
	if remote == "" {
		return SyncResult{Note: "No Git remote. This space is only on this machine."}
	}
	for attempt := range 12 {
		err := s.exchange(ctx, remote, branches)
		if err == nil && s.elsewhere {
			return SyncResult{Note: fmt.Sprintf("%s pushes to a different repository than it fetches from, so the team cannot see your changes. Your developer can choose the shared one with \"git config pandemonium.remote <name>\".", remote)}
		}
		if err == nil {
			return SyncResult{Synced: true}
		}
		var failure *gitError
		if errors.As(err, &failure) && raced.MatchString(failure.stderr) {
			pause(ctx, time.Duration(attempt+1)*100*time.Millisecond)
			continue
		}
		cause := explain(err)
		if failure != nil && refused.MatchString(failure.stderr) {
			return SyncResult{Note: fmt.Sprintf("%s refused the changes, so they are only saved here. %s", remote, cause), Unreachable: cause}
		}
		return SyncResult{Note: fmt.Sprintf("Could not reach %s. Changes are saved here and shared later. %s", remote, cause), Unreachable: cause}
	}
	return SyncResult{Note: "The space is busy. Your changes are saved here and will be shared next time.", Unreachable: "The space is busy"}
}

// parseRefs reads the output of ls-remote --symref.
func parseRefs(out string) (defaultBranch string, refs map[string]string) {
	refs = map[string]string{}
	for line := range strings.Lines(out) {
		value, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if target, symbolic := strings.CutPrefix(value, "ref: refs/heads/"); symbolic {
			if name == "HEAD" {
				defaultBranch = target
			}
		} else if name != "" {
			refs[name] = value
		}
	}
	return defaultBranch, refs
}

func (s *Space) exchange(ctx context.Context, remote string, branches []string) error {
	args := []string{"ls-remote", "--symref", remote, "HEAD", Ref}
	for _, name := range branches {
		args = append(args, "refs/heads/"+name)
	}
	out, err := s.git(ctx, args...)
	if err != nil {
		return err
	}
	main, refs := parseRefs(out)
	s.defaultBranch, s.heads = main, map[string]string{}
	for _, name := range branches {
		s.heads[name] = refs["refs/heads/"+name]
	}
	if s.defaultBranch != "" && refs["HEAD"] != "" {
		s.heads[s.defaultBranch] = refs["HEAD"]
	}
	theirs := refs[Ref]
	if theirs != "" {
		if !s.Has(ctx, theirs) {
			if err := s.fetch(ctx, Ref); err != nil {
				return err
			}
		}
		if err := s.merge(ctx, theirs); err != nil {
			return err
		}
	}
	ours, err := s.head(ctx)
	// Pushing nothing would delete the team's copy.
	if err != nil || ours == theirs || ours == "" {
		return err
	}
	if _, err = s.git(ctx, "push", "--quiet", "--no-verify", "--no-follow-tags", remote, ours+":"+Ref); err != nil {
		return err
	}
	return s.confirm(ctx, remote, ours)
}

// confirm looks whether the push arrived where the team reads, if that has another address. It is often the same place
// by another protocol, but it can also be a fork.
func (s *Space) confirm(ctx context.Context, remote, ours string) error {
	from, err := s.git(ctx, "remote", "get-url", remote)
	if err != nil {
		return nil // An address instead of a name, so there is only one.
	}
	to, err := s.git(ctx, "remote", "get-url", "--push", remote)
	if err != nil || to == from {
		return err
	}
	out, err := s.git(ctx, "ls-remote", remote, Ref)
	if err != nil {
		return err
	}
	_, refs := parseRefs(out)
	// Someone may already have published on top of it. That only shows once their commits are here.
	if theirs := refs[Ref]; theirs != ours {
		if theirs != "" && !s.Has(ctx, theirs) {
			if err := s.fetch(ctx, Ref); err != nil {
				return err
			}
		}
		s.elsewhere = theirs == "" || !s.Ancestor(ctx, ours, theirs)
	}
	return nil
}
