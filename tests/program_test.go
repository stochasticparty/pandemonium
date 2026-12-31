package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/version"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

func TestAnMCPAgentWorksFromAnyClone(t *testing.T) {
	ana, jules := newHub(t).team()
	cmd := exec.Command(os.Args[0], "mcp")
	cmd.Dir = jules.repo
	cmd.Env = append(os.Environ(), "PANDEMONIUM_TEST_RUN=1")
	client := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	check(t, err)
	defer session.Close()
	listed, err := session.ListTools(t.Context(), nil)
	check(t, err)
	var names []string
	texts := []string{session.InitializeResult().Instructions}
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
		texts = append(texts, tool.Description)
	}
	equal(t, names, []string{"answer", "ask", "check_inbox", "escalate", "list_work", "start_work", "update_work"})
	for _, text := range texts {
		if len([]rune(text)) >= 2000 {
			t.Fatalf("Claude Code cuts this off (%d): %s", len(text), text[:60])
		}
	}
	call := func(name string, args object) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		check(t, err)
		return result
	}
	started := call("start_work", object{"goal": "Countdown", "touches": []string{"retryAfter"}})
	var report plans.Report
	data, _ := json.Marshal(started.StructuredContent)
	check(t, json.Unmarshal(data, &report))
	equal(t, report.Work.Actor, space.Actor{Owner: "jules", Name: "Jules Chen", Agent: claude})
	mine := ana.start("Milliseconds", "retryAfter").Work.ID
	ana.question(object{"work": mine, "about": report.Work.ID, "to": "jules", "message": "OK?"})
	note := call("list_work", nil).Content[1].(*mcp.TextContent).Text
	equal(t, note, "Inbox: 1 to answer, 0 for your developer to decide, 1 to read. Call check_inbox.")
	refused := call("update_work", object{"work": mine, "status": "done"})
	equal(t, refused.IsError, true)
	equal(t, refused.Content[0].(*mcp.TextContent).Text, "This work belongs to another developer")
}

func TestTheCommandLineSpeaksForTheDeveloper(t *testing.T) {
	ana, jules := newHub(t).team()
	agent := []string{"CLAUDECODE=1"}
	run := func(env []string, args ...string) string {
		t.Helper()
		out, err := jules.command(env, args...)
		check(t, err)
		return out
	}
	plan := `{"goal":"From a terminal","touches":["a"]}`
	var mine, theirs plans.Report
	check(t, json.Unmarshal([]byte(run(nil, "start_work", plan)), &mine))
	check(t, json.Unmarshal([]byte(run(agent, "start_work", plan)), &theirs))
	equal(t, []space.Agent{mine.Work.Actor.Agent, theirs.Work.Actor.Agent}, []space.Agent{"", claude})
	equal(t, strings.Count(run(nil, "read", `{"type":"plan"}`), `"type": "plan"`), 2)
	if out := run(nil, "init"); !strings.Contains(out, "Joined the intent space “Atlas” as jules") || !strings.Contains(out, "claude mcp add") {
		t.Fatal(out)
	}
	_, err := jules.command(agent, "init")
	fails(t, err, "Ask your developer")
	_, err = jules.command(nil, "web")
	fails(t, err, "Unknown command")

	about := ana.start("Restyle", "a").Work.ID
	q := ana.question(object{"work": about, "about": mine.Work.ID, "to": "jules", "audience": "developer", "message": "Merge the two?"})
	status := run(nil, "status")
	for _, part := range []string{"Atlas · 3 plans, 1 needs you", "WHO", "Waiting for you", "Ana Torres asks: Merge the two?", "pandemonium answer " + q} {
		if !strings.Contains(status, part) {
			t.Fatalf("%q is missing from\n%s", part, status)
		}
	}
	run(nil, "answer", q, "Yes,", "together")
	equal(t, kind(ana.check(claude).Updates, "answer")[0].Answer.Message, "Yes, together")
	if status := run(nil, "status"); !strings.Contains(status, "0 need you") || !strings.Contains(status, "Check against decision") {
		t.Fatal(status)
	}
}

func TestTheManualIsCompleteAndNeverRunsACommand(t *testing.T) {
	h := newHub(t)
	ana := h.clone("Ana Torres")
	page, err := ana.command(nil, "--help")
	check(t, err)
	for _, args := range [][]string{{"help"}, {"init", "--help"}, {"answer", "x", "--help"}, {"start_work", "--help"}} {
		out, err := ana.command(nil, args...)
		check(t, err)
		equal(t, out, page, args...)
	}
	equal(t, git(t, h.path, "for-each-ref"), "", "init --help created a space")
	for line := range strings.Lines(page) {
		if width := len([]rune(strings.TrimRight(line, "\n"))); width > 79 {
			t.Errorf("%d columns: %s", width, line)
		}
	}
	if !strings.Contains(page, "Pandemonium "+version.Current) || strings.Contains(page, "VERSION ") {
		t.Error("the footer does not show the version")
	}
	// Every operation has an entry that names each of its members, with the optional ones in brackets.
	for _, tool := range workspace.Tools {
		_, entry, found := strings.Cut(page, "\n       "+tool.Name+" ")
		if tool.Name == "answer" {
			_, entry, found = strings.Cut(page, "\n       answer question ")
			entry = "question " + entry
		}
		heading, _, _ := strings.Cut(entry, "\n")
		if !found {
			t.Errorf("%s is not in the manual", tool.Name)
		}
		required, _ := tool.Schema["required"].([]string)
		members := strings.Fields(heading)
		equal(t, len(members), len(tool.Schema["properties"].(object)), tool.Name)
		for name := range tool.Schema["properties"].(object) {
			if !slices.Contains(required, name) {
				name = "[" + name + "]"
			}
			if !slices.Contains(members, name) {
				t.Errorf("%s: %s is missing from %q", tool.Name, name, heading)
			}
		}
	}

	brief, err := ana.command(nil, "-h")
	check(t, err)
	equal(t, strings.Contains(brief, "--help"), true)
	_, err = ana.command(nil)
	fails(t, err, "Usage: pandemonium")
}
