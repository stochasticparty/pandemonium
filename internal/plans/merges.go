package plans

import (
	"context"
	"slices"
	"strings"

	"github.com/stochasticparty/pandemonium/internal/space"
)

// track notices when finished work reaches the main branch. Any replica may, since it is a fact about the repository.
func (p *Plans) track(ctx context.Context) (wrote bool, err error) {
	state, err := p.state(ctx)
	if err != nil {
		return false, err
	}
	open := filter(state.Work, func(w *Work) bool { return w.Status == "unmerged" })
	if len(open) == 0 {
		return false, nil
	}
	s := p.space
	base, err := s.Obtain(ctx, s.DefaultBranch())
	if err != nil || base == "" {
		return false, err
	}
	by := p.me
	by.Agent = "Pandemonium"
	for _, w := range open {
		tip, pushed := w.Commit, s.Published(w.Branch)
		if w.Actor.Owner == p.me.Owner {
			found, err := p.finished(ctx, w, base)
			if err != nil {
				return wrote, err
			}
			if found != "" {
				if _, err := s.Put(ctx, space.Tuple{Type: "tip", By: by, Plan: w.ID, Done: w.done, Commit: found}); err != nil {
					return wrote, err
				}
				tip, wrote = found, true
			}
		}
		key := strings.Join([]string{w.ID, w.done, tip, pushed, base}, ",")
		if tip == "" || p.compared[key] {
			continue
		}
		newest, err := p.newest(ctx, w, tip)
		if err != nil {
			return wrote, err
		}
		if newest == "" {
			continue
		}
		if s.Contained(ctx, newest, base) {
			sighting := space.Tuple{Type: "merged", By: by, Plan: w.ID, Done: w.done, Tip: tip, Into: s.DefaultBranch()}
			if _, err := s.Put(ctx, sighting); err != nil {
				return wrote, err
			}
			wrote = true
		}
		p.compared[key] = true
	}
	return wrote, nil
}

// finished finds the commit that has to land for work of this developer, or nothing if there is no news. Commits often
// follow the moment an agent says it is done.
func (p *Plans) finished(ctx context.Context, w *Work, base string) (string, error) {
	s := p.space
	// This clone cannot tell whether its branch is older than a commit it does not have.
	if w.Commit != "" && !s.Has(ctx, w.Commit) {
		return "", nil
	}
	local, err := s.Tip(ctx, w.Branch)
	if err != nil {
		return "", err
	}
	if local == "" {
		if local, err = s.Obtain(ctx, w.Branch); err != nil {
			return "", err
		}
	}
	if local == "" || slices.Contains(w.commits, local) || (w.Commit != "" && s.Ancestor(ctx, local, w.Commit)) {
		return "", nil
	}
	if w.Branch == s.DefaultBranch() {
		return local, nil
	}
	// A branch with nothing of its own yet would look merged. So would one that was merged before this work began.
	if !s.HasOwnWork(ctx, local, base) {
		return "", nil
	}
	made, err := s.Committed(ctx, local)
	if err != nil || (made < w.Time && s.Contained(ctx, local, base)) {
		return "", err
	}
	return local, nil
}

// newest is the commit that has to land: the one the developer finished, or what was pushed to the branch since. It is
// nothing if this clone cannot tell.
func (p *Plans) newest(ctx context.Context, w *Work, tip string) (string, error) {
	s := p.space
	pushed := s.Published(w.Branch)
	if pushed != "" && pushed != tip {
		if _, err := s.Obtain(ctx, w.Branch); err != nil {
			return "", err
		}
	}
	if !s.Has(ctx, tip) {
		return "", nil
	}
	if pushed == "" || pushed == tip || w.Branch == s.DefaultBranch() || s.Ancestor(ctx, pushed, tip) {
		return tip, nil
	}
	if s.Ancestor(ctx, tip, pushed) {
		return pushed, nil
	}
	// One of them was rewritten. The finished commit may not have been pushed yet.
	before, err := s.Committed(ctx, tip)
	if err != nil {
		return "", err
	}
	after, err := s.Committed(ctx, pushed)
	if err != nil || after < before {
		return tip, err
	}
	return pushed, nil
}
