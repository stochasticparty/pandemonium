// Package workspace offers the operations that agents and developers use in one repository.
package workspace

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
)

var (
	outsideSlug = regexp.MustCompile(`[^a-z0-9_\s-]`)
	slugSpace   = regexp.MustCompile(`[_\s]+`)
)

func slug(name string) string {
	plain := outsideSlug.ReplaceAllString(strings.ToLower(norm.NFKD.String(name)), "")
	return slugSpace.ReplaceAllString(strings.TrimSpace(plain), "-")
}

// Workspace is the intent space of the Git repository this developer is working in. Their Git name is their identity.
type Workspace struct {
	Me    space.Actor
	Space *space.Space
	Plans *plans.Plans
}

// Open finds the space and the developer for the repository at dir.
func Open(ctx context.Context, dir string) (*Workspace, error) {
	s, private, err := space.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	name, err := s.Config(ctx, "user.name")
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, errors.New(`Set your name first with: git config --global user.name "Your Name"`)
	}
	id, err := s.Config(ctx, "pandemonium.id")
	if err != nil {
		return nil, err
	}
	me := space.Actor{Owner: cmp.Or(id, slug(name)), Name: name}
	if me.Owner == "" {
		return nil, errors.New("Choose an ID first with: git config --global pandemonium.id your-id")
	}
	return &Workspace{me, s, plans.New(s, private, me)}, nil
}

// As is this developer, acting through an agent if one is named.
func (w *Workspace) As(agent string) space.Actor {
	actor := w.Me
	actor.Agent = space.Agent(agent)
	return actor
}
