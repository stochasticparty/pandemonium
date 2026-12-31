package space

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type gitError struct {
	err    error
	stderr string
}

func (e *gitError) Error() string {
	if line := strings.TrimSpace(e.stderr); line != "" {
		return line
	}
	return e.err.Error()
}

func (e *gitError) Unwrap() error { return e.err }

// explain picks the line that says what went wrong. Git explains itself first and gives general advice after that.
func explain(err error) string {
	cause := explanation.FindString(err.Error())
	if cause == "" {
		cause, _, _ = strings.Cut(err.Error(), "\n")
	}
	reason := []rune(credentials.ReplaceAllString(cause, "//"))
	return string(reason[:min(len(reason), 200)])
}

type gitInput struct {
	stdin []byte
	env   []string
}

func (s *Space) run(ctx context.Context, in gitInput, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Project hooks must not run for these commits.
	config := []string{"core.hooksPath=/dev/null", "core.fsmonitor=false", "core.splitIndex=false", "index.sparse=false"}
	var full []string
	for _, c := range config {
		full = append(full, "-c", c)
	}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir = s.repo
	// Nothing may stop to ask for a password.
	cmd.Env = append(append(os.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0"), in.env...)
	// Commits need an address. Git only falls back on this one if the developer has not set any.
	if os.Getenv("EMAIL") == "" {
		cmd.Env = append(cmd.Env, "EMAIL=pandemonium@example.invalid")
	}
	cmd.Stdin = bytes.NewReader(in.stdin)
	// Do not wait forever for an ssh that outlives a cancelled git.
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Git itself succeeded if only a helper it left behind, such as a shared ssh connection, still holds the output.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("Git is not installed, or not on the PATH")
		}
		if ctx.Err() != nil {
			return nil, &gitError{err: errors.New("git took too long")}
		}
		return nil, &gitError{err, stderr.String()}
	}
	return stdout.Bytes(), nil
}

func (s *Space) git(ctx context.Context, args ...string) (string, error) {
	out, err := s.run(ctx, gitInput{}, args...)
	return strings.TrimSpace(string(out)), err
}

// ask returns nothing when git has no answer, which it reports by exiting with 1. Any other failure says nothing
// about the answer, so it must not be mistaken for one.
func (s *Space) ask(ctx context.Context, args ...string) (string, error) {
	out, err := s.git(ctx, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return out, err
}

func (s *Space) ok(ctx context.Context, args ...string) bool {
	_, err := s.git(ctx, args...)
	return err == nil
}

func (s *Space) Config(ctx context.Context, key string) (string, error) {
	return s.ask(ctx, "config", "--get", key)
}

// Remote is the one the team shares, or nothing if there is none yet. A session can outlive that, so look again.
func (s *Space) Remote(ctx context.Context) (string, error) {
	if s.remote != "" {
		return s.remote, nil
	}
	list, err := s.git(ctx, "remote")
	if err != nil {
		return "", err
	}
	name, err := s.Config(ctx, "pandemonium.remote")
	if err != nil {
		return "", err
	}
	names := strings.Fields(list)
	if name == "" && slices.Contains(names, "origin") {
		name = "origin"
	} else if name == "" && len(names) > 0 {
		name = names[0]
	}
	s.remote = name
	return name, nil
}
