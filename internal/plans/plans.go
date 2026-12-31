// Package plans turns the tuples in a space into plans, questions and decisions, and adds to them.
package plans

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/version"
)

// Plans holds the operations agents and developers use. Each one adds a tuple, then exchanges tuples with the team.
type Plans struct {
	space   *space.Space
	private string
	me      space.Actor

	// One operation at a time in this process. Other processes and machines are reconciled by the merge.
	mu       sync.Mutex
	folded   *State
	foldedAt string
	compared map[string]bool
	// Questions asked in this session whose answer it has not acknowledged. Another session may have.
	awaiting map[string]bool
}

// New gives a developer the plans kept in a space. The private folder is for what stays on this machine.
func New(s *space.Space, private string, me space.Actor) *Plans {
	return &Plans{space: s, private: private, me: me, compared: map[string]bool{}, awaiting: map[string]bool{}}
}

// Do runs one operation, once there is a space to run it in. Listing, planning and asking all go through here.
func (p *Plans) Do(ctx context.Context, operation func() (any, error)) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ready(ctx); err != nil {
		return nil, err
	}
	return operation()
}

// Sync exchanges tuples with the team and notices finished work that has been merged.
func (p *Plans) Sync(ctx context.Context) (space.SyncResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sync(ctx)
}

func (p *Plans) state(ctx context.Context) (*State, error) {
	tuples, err := p.space.Tuples(ctx)
	if err != nil {
		return nil, err
	}
	if p.folded == nil || p.foldedAt != p.space.Loaded() {
		p.folded, p.foldedAt = Fold(tuples), p.space.Loaded()
	}
	return p.folded, nil
}

func (p *Plans) sync(ctx context.Context) (space.SyncResult, error) {
	branches, err := p.unmerged(ctx)
	if err != nil {
		return space.SyncResult{}, err
	}
	result := p.space.Sync(ctx, branches)
	// The exchange may have brought finished work whose branch it did not ask about yet.
	if now, err := p.unmerged(ctx); err != nil {
		return space.SyncResult{}, err
	} else if result.Synced && slices.ContainsFunc(now, func(b string) bool { return !slices.Contains(branches, b) }) {
		result = p.space.Sync(ctx, now)
	}
	if result.Synced {
		wrote, err := p.track(ctx)
		if err != nil {
			// Noticing a merge can wait until next time. The exchange itself worked.
			fmt.Fprintln(os.Stderr, "pandemonium: could not check for merges:", err)
		}
		if wrote {
			result = p.space.Sync(ctx, nil)
		}
	}
	tuples, err := p.space.Tuples(ctx)
	if err != nil {
		return space.SyncResult{}, err
	}
	result.Outdated = outdated(tuples)
	return result, nil
}

// unmerged lists the branches of finished work that has not landed.
func (p *Plans) unmerged(ctx context.Context) ([]string, error) {
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	branches := []string{}
	for _, w := range state.Work {
		if w.Status == "unmerged" {
			branches = append(branches, w.Branch)
		}
	}
	return unique(branches), nil
}

// outdated explains when a teammate's records come from a newer version than this process runs.
func outdated(tuples []*space.Tuple) string {
	var newest *space.Tuple
	for _, t := range tuples {
		if t.V > space.Format || version.Newer(t.App, version.Current) {
			if newest == nil || version.Newer(t.App, newest.App) {
				newest = t
			}
		}
	}
	if newest == nil {
		return ""
	}
	theirs := cmp.Or(newest.App, "a newer version")
	return fmt.Sprintf("%s uses Pandemonium %s and this session runs %s, so it may show some records differently. Run \"pandemonium update\", then start a new agent session.",
		newest.By.Name, theirs, version.Current)
}

// Init creates the space, or joins the one the remote already has.
func (p *Plans) Init(ctx context.Context, project string) (name string, created bool, result space.SyncResult, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if result, err = p.sync(ctx); err != nil {
		return
	}
	state, err := p.state(ctx)
	if err != nil || state.Project != "" {
		if err == nil {
			name = state.Project
		}
		return
	}
	// The team may have a space that this clone cannot see. A second one would compete with it.
	if err = missing(result); err != nil {
		return
	}
	if _, err = p.space.Put(ctx, space.Tuple{Type: "space", By: p.me, Project: project}); err != nil {
		return
	}
	result, err = p.sync(ctx)
	return project, true, result, err
}

// ready makes sure there is a space, looking at the remote once if this clone has none yet.
func (p *Plans) ready(ctx context.Context) error {
	state, err := p.state(ctx)
	if err != nil || state.Project != "" {
		return err
	}
	result, err := p.sync(ctx)
	if err != nil {
		return err
	}
	if state, err = p.state(ctx); err == nil && state.Project == "" {
		if err := missing(result); err != nil {
			return err
		}
		err = errors.New("This repository has no intent space yet. A developer can create one with \"pandemonium init\".")
	}
	return err
}

// missing explains why there may be a space even though none was found.
func missing(result space.SyncResult) error {
	if result.Unreachable != "" {
		return errors.New("Could not check whether the team has an intent space. Try again once the remote can be reached. " + result.Unreachable)
	}
	if result.Outdated != "" {
		return errors.New(result.Outdated)
	}
	return nil
}

func find[T any](ctx context.Context, p *Plans, id, missing string, look func(*State, string) *T) (*T, error) {
	for attempt := range 2 {
		if attempt == 1 {
			if _, err := p.sync(ctx); err != nil {
				return nil, err
			}
		}
		state, err := p.state(ctx)
		if err != nil {
			return nil, err
		}
		if record := look(state, id); record != nil {
			return record, nil
		}
	}
	return nil, errors.New(missing)
}

func (p *Plans) findWork(ctx context.Context, id string) (*Work, error) {
	return find(ctx, p, id, "Work not found", (*State).work)
}

func (p *Plans) developers(state *State) []Person {
	me := Person{p.me.Owner, p.me.Name}
	return append([]Person{me}, filter(state.People, func(o Person) bool { return o.Owner != me.Owner })...)
}
