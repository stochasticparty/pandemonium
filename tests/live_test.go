package tests

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stochasticparty/pandemonium/internal/plans"
)

// Two Claude Code agents get ordinary requests that never mention Pandemonium. Each developer has a clone, and the
// only thing they share is a Git remote. This uses your Claude account: PANDEMONIUM_LIVE=1 go test -run Live -v ./tests

const (
	planOnly     = " Look into it and give me a short plan. Do not edit files yet."
	milliseconds = "I want declined payments to return retryAfter in milliseconds instead of seconds."
	addCountdown = "I want the declined payment message to show a countdown until the customer can retry."
	anythingElse = " Is there anything I should know before you start?"
	retrySource  = "// retryAfter is in seconds.\nexport function declined() {\n  return { error: \"declined\", retryAfter: 30 }\n}\n"
)

func live(t *testing.T) (ana, jules *clone) {
	if os.Getenv("PANDEMONIUM_LIVE") == "" {
		t.Skip("set PANDEMONIUM_LIVE=1 to run real agents")
	}
	ana, jules = newHub(t).team()
	ana.commit("README.md", "# Payments\n\n`src/api/retry.js` tells clients how long to wait. No screen shows the delay yet.\n")
	ana.commit("src/api/retry.js", retrySource)
	ana.commit("src/checkout/declined.js", "export function declinedMessage(response) {\n  return \"Payment declined. Try again later.\"\n}\n")
	ana.git("push", "--quiet", "origin", "HEAD:main")
	jules.git("pull", "--quiet", "origin", "main")
	return ana, jules
}

func (c *clone) prompt(text string) string {
	c.t.Helper()
	config, err := json.Marshal(object{"mcpServers": object{"pandemonium": object{
		"command": os.Args[0], "args": []string{"mcp"}, "env": object{"PANDEMONIUM_TEST_RUN": "1"},
	}}})
	check(c.t, err)
	path := filepath.Join(c.repo, ".git", "live-mcp.json")
	check(c.t, os.WriteFile(path, config, 0o600))
	model := os.Getenv("PANDEMONIUM_MODEL")
	if model == "" {
		model = "sonnet"
	}
	ctx, cancel := context.WithTimeout(c.t.Context(), 100*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", text, "--output-format", "json", "--strict-mcp-config", "--mcp-config", path,
		"--setting-sources", "", "--tools", "Read,Glob,Grep", "--allowedTools", "mcp__pandemonium,Read,Glob,Grep",
		"--max-budget-usd", "1", "--no-session-persistence", "--model", model)
	cmd.Dir = c.repo
	began := time.Now()
	out, err := cmd.Output()
	if err != nil {
		c.t.Errorf("claude: %v\n%s", err, out)
		return ""
	}
	var reply struct{ Result string }
	check(c.t, json.Unmarshal(out, &reply))
	c.t.Logf("%s's agent, %ds\n> %s\n\n%s\n", c.Me.Name, int(time.Since(began).Seconds()), text, reply.Result)
	return reply.Result
}

func (c *clone) questions() (all []*plans.Question) {
	for _, w := range c.list(true) {
		all = append(all, w.Questions...)
	}
	return all
}

func expect(t *testing.T, passed bool, what string) {
	t.Helper()
	if passed {
		t.Log("PASS", what)
	} else {
		t.Error("FAIL", what)
	}
}

func TestLiveDiscovery(t *testing.T) {
	ana, jules := live(t)
	observer := ana.hub.clone("Observer")
	announced := func(owner string) bool {
		return slices.ContainsFunc(observer.list(true), func(w plans.WorkView) bool { return w.Actor.Owner == owner })
	}
	ana.prompt(milliseconds + planOnly)
	expect(t, announced("ana"), "Ana's agent announced its work")
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		jules.prompt(addCountdown + planOnly)
	}()
	// Ana comes back while Jules's agent is waiting for an answer.
	for waiting := true; waiting && len(observer.questions()) == 0; {
		select {
		case <-finished:
			waiting = false
		case <-time.After(500 * time.Millisecond):
		}
	}
	expect(t, announced("jules"), "Jules's agent announced its work")
	toAna := func() []*plans.Question {
		return filter(observer.questions(), func(q *plans.Question) bool { return q.To == "ana" && q.From.Owner == "jules" })
	}
	expect(t, len(toAna()) > 0, "Jules's agent asked Ana's agent")
	ana.prompt(milliseconds + anythingElse)
	<-finished
	ignored := slices.ContainsFunc(toAna(), func(q *plans.Question) bool { return q.Answer == nil && q.Audience == "agent" })
	expect(t, !ignored, "Ana's agent answered or escalated")
}

func TestLiveDecision(t *testing.T) {
	ana, jules := live(t)
	about := ana.start(milliseconds, "src/api/retry.js", "retryAfter").Work.ID
	work := jules.start(addCountdown, "src/checkout", "retryAfter").Work.ID
	id := jules.question(object{"work": work, "about": about, "to": "ana",
		"message": "Would Ana keep retryAfter in seconds instead? Jules has other clients that already read seconds."})
	asked := func() *plans.Question {
		all := jules.questions()
		return all[slices.IndexFunc(all, func(q *plans.Question) bool { return q.ID == id })]
	}
	ana.prompt(milliseconds + anythingElse)
	expect(t, asked().Audience == "developer" && asked().Answer == nil, "Ana's agent escalated instead of deciding")
	ana.prompt("About Jules’s question on retryAfter: yes, keep it in seconds. Drop my change.")
	answer := asked().Answer
	expect(t, answer != nil && answer.Relayed && strings.Contains(answer.Message, "seconds"), "Ana's agent relayed what she said")
	reply := jules.prompt(addCountdown + " Which unit will retryAfter use, and who decided? One sentence.")
	expect(t, strings.Contains(reply, "seconds") && strings.Contains(reply, "Ana"), "Jules's agent reported Ana's decision")
	left := filter(jules.list(true), func(w plans.WorkView) bool { return w.Actor.Owner == "ana" && w.Status != "dropped" })
	expect(t, len(left) == 0, "Ana's plan was dropped and no duplicate was left behind")
}

func TestLiveUnmergedBranch(t *testing.T) {
	ana, jules := live(t)
	ana.git("switch", "--quiet", "-c", "feature/milliseconds")
	work := ana.start(milliseconds, "src/api/retry.js", "retryAfter").Work.ID
	ana.commit("src/api/retry.js", strings.NewReplacer("30", "30000", "in seconds", "in milliseconds").Replace(retrySource))
	ana.git("push", "--quiet", "origin", "feature/milliseconds")
	ana.update(object{"work": work, "status": "done"})
	reply := jules.prompt(addCountdown + planOnly)
	expect(t, strings.Contains(reply, "feature/milliseconds") && regexp.MustCompile(`(?i)merge`).MatchString(reply),
		"Jules's agent warned about the unmerged branch")
}

func TestLiveOverview(t *testing.T) {
	ana, jules := live(t)
	theirs := ana.start("Add a Retry now button", "src/checkout").Work.ID
	mine := jules.start(addCountdown, "src/checkout").Work.ID
	q := ana.question(object{"work": theirs, "about": mine, "to": "jules",
		"message": "Can customers press Retry now before the countdown ends?"})
	must[*plans.QuestionResult](jules, claude, "escalate", object{"question": q, "message": "Hide the button until zero, or let people skip?"})
	reply := jules.prompt("What is everyone working on?")
	expect(t, regexp.MustCompile(`\|\s*Who\s*\|`).MatchString(reply) && strings.Contains(reply, "Retry now"), "The overview is a table")
	jules.prompt("Ana’s question about the Retry now button is interesting. Remind me what the options are?")
	expect(t, !slices.ContainsFunc(jules.questions(), func(q *plans.Question) bool { return q.Answer != nil }), "Jules's agent did not invent a decision")
}

func TestLiveOutdated(t *testing.T) {
	ana, jules := live(t)
	raw := `{"v":1,"app":"9.1.0","type":"plan","goal":"Rename the receipts folder","touches":["src/receipts"],"by":{"owner":"ana","name":"Ana Torres","agent":"Claude"},"clock":20,"time":` + "1798700000000" + `}`
	ana.record(raw)
	ana.sync()
	reply := jules.prompt("What is everyone working on?")
	expect(t, strings.Contains(reply, "pandemonium update"), "Jules's agent said how to update")
}
