package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/stochasticparty/pandemonium/internal/plans"
)

type overview struct{ *plans.Listing }

func shorten(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}

func (l overview) name(owner string) string {
	for _, person := range l.Team.Developers {
		if person.Owner == owner {
			return person.Name
		}
	}
	return owner
}

func (l overview) statusOf(w plans.WorkView) string {
	switch {
	case w.Live() && len(w.Review) > 0:
		return "Check against decision"
	case w.Status == "unmerged":
		return "Done, not merged"
	case w.Status == "active" && len(w.WaitingFor) > 0:
		waiting := w.WaitingFor[0]
		who := l.name(waiting.To)
		if waiting.To == l.You.Owner {
			who = "you"
		}
		if waiting.Audience == "agent" {
			if who == "you" {
				return "Waiting for your agent"
			}
			return "Waiting for " + who + "'s agent"
		}
		return "Waiting for " + who
	}
	return strings.ToUpper(w.Status[:1]) + w.Status[1:]
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// print writes the overview a developer sees in the terminal.
func (l overview) print(out io.Writer) {
	pending := l.Pending
	fmt.Fprintf(out, "%s · %s, %s\n", l.Team.Project, count(len(l.Work), "plan", "plans"), count(len(pending), "needs you", "need you"))
	if len(l.Work) > 0 {
		fmt.Fprintln(out)
		table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "WHO\tPLAN\tBRANCH\tSTATUS")
		for _, w := range l.Work {
			who := w.Actor.Name
			if w.Actor.Owner == l.You.Owner {
				who = "You"
			}
			branch := w.Branch
			if branch == "" {
				branch = "-"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", who, shorten(w.Goal, 60), shorten(branch, 32), l.statusOf(w))
		}
		table.Flush()
	}
	for _, q := range pending {
		fmt.Fprintf(out, "\n%s asks: %s\n", q.From.Name, q.Message)
		if q.Escalation != nil {
			fmt.Fprintf(out, "  %s\n", q.Escalation.Message)
		}
		fmt.Fprintf(out, "  Tell your agent, or run: pandemonium answer %s \"your answer\"\n", q.ID)
	}
	for _, note := range []string{l.Space.Note, l.Space.Outdated} {
		if note != "" {
			fmt.Fprintf(out, "\n%s\n", note)
		}
	}
}
