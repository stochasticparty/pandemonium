// Package cli is the command line.
package cli

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stochasticparty/pandemonium/internal/plans"
	"github.com/stochasticparty/pandemonium/internal/server"
	"github.com/stochasticparty/pandemonium/internal/update"
	"github.com/stochasticparty/pandemonium/internal/version"
	"github.com/stochasticparty/pandemonium/internal/workspace"
)

const usage = `Usage: pandemonium <command>

  init [project]          Create the intent space for this Git repository, or join the existing one
  status                  Show the team's plans and the questions waiting for you
  answer <id> <answer>    Decide a question yourself instead of through your agent
  read [pattern]          List raw records, for example '{"type":"answer"}'
  mcp                     Run the MCP server for a coding agent
  update                  Install the latest version
  version                 Print the version

Try "pandemonium --help" for the manual page.
`

//go:embed manual.txt
var manual string

var plainWord = regexp.MustCompile(`^[\w@%+=:,./\\-]+$`)

func quote(word string) string {
	if plainWord.MatchString(word) {
		return word
	}
	return `"` + word + `"`
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(strings.TrimSpace(usage))
	}
	command, rest := args[0], args[1:]
	dir := cmp.Or(os.Getenv("PANDEMONIUM_REPO"), ".")
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// A coding agent's shell says so. Anything else is taken to be the developer.
	agent := os.Getenv("PANDEMONIUM_AGENT")
	if agent == "" && os.Getenv("CLAUDECODE") != "" {
		agent = "Claude"
	}

	// Checked before anything else, so that asking about a command can never run it.
	if command == "help" || slices.Contains(args, "--help") {
		fmt.Fprint(out, strings.Replace(manual, "Pandemonium VERSION", fmt.Sprintf("%-19s", "Pandemonium "+version.Current), 1))
		return nil
	}
	switch command {
	case "-h":
		fmt.Fprint(out, usage)
		return nil
	case "version", "-v", "--version":
		fmt.Fprintln(out, version.Current)
		return nil
	case "mcp":
		return server.Run(ctx, dir)
	case "update":
		path, err := os.Executable()
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err != nil {
			return err
		}
		return update.Install(ctx, cmp.Or(os.Getenv("PANDEMONIUM_DOWNLOAD"), update.Latest), path, out)
	}

	tool := workspace.FindTool(command)
	if tool == nil && !slices.Contains([]string{"init", "status", "read"}, command) {
		return fmt.Errorf("Unknown command %q. Try pandemonium --help", command)
	}
	w, err := workspace.Open(ctx, dir)
	if err != nil {
		return err
	}
	actor := w.As(agent)
	switch {
	case command == "init":
		if agent != "" {
			return errors.New("Creating a space publishes to the Git remote. Ask your developer to run this.")
		}
		return initialize(ctx, w, strings.Join(rest, " "), out)
	case command == "status":
		result, err := w.Execute(ctx, actor, "list_work", nil)
		if err != nil {
			return err
		}
		overview{result.(*plans.Listing)}.print(out)
		return nil
	case command == "read":
		pattern := map[string]any{}
		if len(rest) > 0 {
			if err := json.Unmarshal([]byte(rest[0]), &pattern); err != nil {
				return fmt.Errorf("Expected a JSON pattern: %w", err)
			}
		}
		if _, err := w.Plans.Sync(ctx); err != nil {
			return err
		}
		found, err := w.Space.Read(ctx, pattern)
		if err != nil {
			return err
		}
		return printJSON(out, found)
	}
	var input json.RawMessage
	if command == "answer" && len(rest) > 1 && !strings.HasPrefix(rest[0], "{") {
		if input, err = json.Marshal(map[string]any{"question": rest[0], "message": strings.Join(rest[1:], " ")}); err != nil {
			return err
		}
	} else if len(rest) > 0 {
		input = json.RawMessage(rest[0])
	}
	result, err := w.Execute(ctx, actor, command, input)
	if err != nil {
		return err
	}
	return printJSON(out, result)
}

func initialize(ctx context.Context, w *workspace.Workspace, project string, out io.Writer) error {
	name, created, result, err := w.Plans.Init(ctx, cmp.Or(project, filepath.Base(w.Space.Folder(ctx))))
	if err != nil {
		return err
	}
	verb := "Joined"
	if created {
		verb = "Created"
	}
	fmt.Fprintf(out, "%s the intent space “%s” as %s.\n", verb, name, w.Me.Owner)
	if remote, err := w.Space.Remote(ctx); err == nil && result.Synced {
		fmt.Fprintf(out, "Everyone who can read %s can read its plans and questions.\n", remote)
	}
	for _, note := range []string{result.Note, result.Outdated} {
		if note != "" {
			fmt.Fprintln(out, note)
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, `
Connect your agent once:
  claude mcp add --scope user pandemonium -- %[1]s mcp
  codex mcp add pandemonium -- %[1]s mcp

Then ask it for a feature, or “what is everyone working on?”
`, quote(self))
	return nil
}

// Main runs the command given on the command line.
func Main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
