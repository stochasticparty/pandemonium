package space

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// DefaultBranch is the remote's main branch, as of the last exchange.
func (s *Space) DefaultBranch() string { return s.defaultBranch }

// Published is the commit a remote branch pointed to at the last exchange, or nothing if it did not exist.
func (s *Space) Published(branch string) string { return s.heads[branch] }

// Branch is the branch that work is on: the one named, or else the one checked out here. It is nothing on the default
// branch, where finished work needs no merge.
func (s *Space) Branch(ctx context.Context, named string) (string, error) {
	if named == "" {
		// Not --short, which adds "heads/" when a tag has the same name.
		ref, err := s.ask(ctx, "symbolic-ref", "--quiet", "HEAD")
		if err != nil {
			return "", err
		}
		if named = strings.TrimPrefix(ref, "refs/heads/"); named == "" {
			return "", nil
		}
	}
	main, err := s.mainBranch(ctx)
	if err != nil {
		return "", err
	}
	if named == main || (main == "" && (named == "main" || named == "master")) {
		return "", nil
	}
	return named, nil
}

// mainBranch is the default branch as far as this clone knows. Before the first exchange that can be out of date or
// missing. Work that is recorded on the default branch because of that is closed once it has been pushed.
func (s *Space) mainBranch(ctx context.Context) (string, error) {
	if s.defaultBranch != "" {
		return s.defaultBranch, nil
	}
	remote, err := s.Remote(ctx)
	if err != nil || remote == "" {
		return "", err
	}
	prefix := "refs/remotes/" + remote + "/"
	// There is no such ref for a remote that is only an address. The usual names are recognized without it.
	ref, _ := s.ask(ctx, "symbolic-ref", "--quiet", prefix+"HEAD")
	return strings.TrimPrefix(ref, prefix), nil
}

func (s *Space) Tip(ctx context.Context, branch string) (string, error) {
	return s.ask(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
}

// Has reports whether this clone holds a commit.
func (s *Space) Has(ctx context.Context, commit string) bool {
	// In a partial clone, looking must not fetch the commit.
	_, err := s.run(ctx, gitInput{env: []string{"GIT_NO_LAZY_FETCH=1"}}, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// Committed is when a commit was made, in milliseconds, rounded up because Git only keeps seconds.
func (s *Space) Committed(ctx context.Context, commit string) (int64, error) {
	out, err := s.git(ctx, "show", "--no-patch", "--format=%ct", commit)
	if err != nil {
		return 0, err
	}
	seconds, err := strconv.ParseInt(out, 10, 64)
	return seconds*1000 + 999, err
}

func (s *Space) Ancestor(ctx context.Context, a, b string) bool {
	return s.ok(ctx, "merge-base", "--is-ancestor", a, b)
}

// Obtain gets a remote branch's commits without moving origin/<branch>. Doing that behind someone's back would
// defeat push --force-with-lease.
func (s *Space) Obtain(ctx context.Context, branch string) (string, error) {
	commit := s.heads[branch]
	if commit == "" || s.Has(ctx, commit) {
		return commit, nil
	}
	return commit, s.fetch(ctx, "refs/heads/"+branch)
}

// fetch gets a ref's commits and moves nothing here, whatever the remote's own refspec says.
func (s *Space) fetch(ctx context.Context, ref string) error {
	remote, err := s.Remote(ctx)
	if err != nil {
		return err
	}
	args := []string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-gc", "--no-recurse-submodules", "--refmap="}
	if ref == Ref {
		// A partial clone would otherwise ask for every record separately.
		args = append(args, "--no-filter")
	}
	_, err = s.git(ctx, append(args, remote, ref)...)
	return err
}

// A branch that just sits on the main line looks the same as one that was fast-forwarded, so claim nothing.
func (s *Space) HasOwnWork(ctx context.Context, commit, base string) bool {
	if !s.Has(ctx, commit) || !s.Has(ctx, base) {
		return false
	}
	if !s.Ancestor(ctx, commit, base) {
		return true
	}
	line, err := s.git(ctx, "rev-list", "--first-parent", base)
	return err == nil && !slices.Contains(strings.Split(line, "\n"), commit)
}

// Merging would change nothing, so the work is already there. This also recognizes squashes and rebases.
func (s *Space) Contained(ctx context.Context, commit, base string) bool {
	if s.Ancestor(ctx, commit, base) {
		return true
	}
	merged, err := s.git(ctx, "merge-tree", "--write-tree", base, commit)
	if err != nil {
		return false
	}
	tree, err := s.git(ctx, "rev-parse", base+"^{tree}")
	return err == nil && merged == tree
}
