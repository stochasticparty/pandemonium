package plans

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/stochasticparty/pandemonium/internal/space"
)

type Update struct {
	ID       string      `json:"id"`
	Kind     string      `json:"kind"`
	From     space.Actor `json:"from"`
	Work     string      `json:"work,omitempty"`
	About    string      `json:"about,omitempty"`
	Message  string      `json:"message"`
	Time     int64       `json:"time"`
	Overlap  []string    `json:"overlap,omitempty"`
	Question string      `json:"question,omitempty"`
	Answer   *Answer     `json:"answer,omitempty"`
	Others   *[]Answer   `json:"otherAnswers,omitempty"`
}

type Inbox struct {
	Reply   []*Question       `json:"reply"`
	Decide  []*Question       `json:"decide"`
	Updates []Update          `json:"updates"`
	Waiting []*Question       `json:"waiting"`
	Space   *space.SyncResult `json:"space,omitempty"`
}

// CheckInbox takes the lock itself, so other calls can go ahead while it waits.
func (p *Plans) CheckInbox(ctx context.Context, actor space.Actor, seen []string, wait time.Duration) (*Inbox, error) {
	deadline := time.Now().Add(wait)
	look := func() (*Inbox, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.ready(ctx); err != nil {
			return nil, err
		}
		// Reading alone never clears an update, so a lost response can be fetched again.
		if err := p.markSeen(actor, seen); err != nil {
			return nil, err
		}
		state, err := p.state(ctx)
		if err != nil {
			return nil, err
		}
		for id := range p.awaiting {
			if q := state.question(id); q != nil && q.Answer != nil && slices.Contains(seen, q.Answer.ID) {
				delete(p.awaiting, id)
			}
		}
		result, err := p.sync(ctx)
		if err != nil {
			return nil, err
		}
		inbox, err := p.inbox(ctx, actor)
		if err != nil {
			return nil, err
		}
		inbox.Space = &result
		var told []string
		for _, u := range inbox.Updates {
			if u.Answer != nil {
				told = append(told, shown(u.Answer))
			}
		}
		p.note(actor, told)
		return inbox, nil
	}
	for {
		inbox, err := look()
		left := time.Until(deadline)
		if err != nil || len(inbox.Reply)+len(inbox.Updates) > 0 || left <= 0 {
			return inbox, err
		}
		select {
		case <-time.After(min(left, 2*time.Second)):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Unread counts what is waiting without contacting the remote.
func (p *Plans) Unread(ctx context.Context, actor space.Actor) (*Inbox, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inbox(ctx, actor)
}

func (p *Plans) inbox(ctx context.Context, actor space.Actor) (*Inbox, error) {
	state, err := p.state(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, id := range p.seen(actor) {
		seen[id] = true
	}
	agent := actor.Agent != ""
	inbox := &Inbox{Reply: []*Question{}, Decide: []*Question{}, Updates: []Update{}, Waiting: []*Question{}}
	for _, q := range state.Questions {
		recipient := q.To == actor.Owner
		asker := q.From.Identity() == actor.Identity()
		switch {
		case q.Status == "open" && recipient && (q.Audience == "agent") == agent:
			inbox.Reply = append(inbox.Reply, q)
		case q.Status == "open" && recipient && agent:
			inbox.Decide = append(inbox.Decide, q)
		case q.Status == "open" && asker:
			inbox.Waiting = append(inbox.Waiting, q)
		case q.Status == "answered" && (!seen[q.Answer.ID] || p.awaiting[q.ID]):
			// A developer's decision reaches both agents, not just the one who asked.
			if asker || (recipient && agent && q.Answer.Actor.Identity() != actor.Identity()) {
				inbox.Updates = append(inbox.Updates, Update{
					ID: q.Answer.ID, Kind: "answer", From: q.From, Work: q.Work, About: q.About, Message: q.Message,
					Time: q.Answer.Time, Question: q.ID, Answer: q.Answer, Others: &q.OtherAnswers,
				})
			}
		}
	}
	if !agent {
		return inbox, nil
	}
	for _, mine := range state.Work {
		if mine.Status != "active" || mine.Actor.Owner != actor.Owner {
			continue
		}
		for _, other := range state.Work {
			if !other.Live() || other.Actor.Owner == actor.Owner || seen[notice(mine, other)] {
				continue
			}
			if shared := overlap(mine.Touches, other.Touches); len(shared) > 0 {
				inbox.Updates = append(inbox.Updates, Update{
					ID: notice(mine, other), Kind: "overlap", From: other.Actor, Work: other.ID, About: mine.ID,
					Message: other.Goal, Overlap: shared, Time: other.Updated,
				})
			}
		}
	}
	return inbox, nil
}

// What someone has read is private to this machine. Losing it only shows an update again.
func (p *Plans) seenFile(actor space.Actor) string {
	return filepath.Join(p.private, "seen-"+url.PathEscape(actor.Identity())+".json")
}

func (p *Plans) seen(actor space.Actor) []string {
	var seen []string
	if data, err := os.ReadFile(p.seenFile(actor)); err == nil {
		json.Unmarshal(data, &seen)
	}
	return seen
}

// note is markSeen for what a result shows by itself. The operation has been recorded, so failing now would only get it
// repeated.
func (p *Plans) note(actor space.Actor, items []string) {
	if err := p.markSeen(actor, items); err != nil {
		fmt.Fprintln(os.Stderr, "pandemonium: could not note what was shown:", err)
	}
}

// shown marks a decision that was part of some result. That is less than being acknowledged as read.
func shown(a *Answer) string { return "shown:" + a.ID }

func (p *Plans) show(actor space.Actor, views ...WorkView) {
	var told []string
	for _, view := range views {
		for _, q := range view.Questions {
			if q.decided() {
				told = append(told, shown(q.Answer))
			}
		}
	}
	p.note(actor, told)
}

func (p *Plans) markSeen(actor space.Actor, items []string) error {
	if len(items) == 0 {
		return nil
	}
	data, err := json.Marshal(unique(append(p.seen(actor), items...)))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.private, 0o755); err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s.%d", p.seenFile(actor), os.Getpid())
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, p.seenFile(actor))
}
