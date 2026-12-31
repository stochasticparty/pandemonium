// Package update replaces the program with the latest release.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/stochasticparty/pandemonium/internal/version"
)

// Latest is where the newest release is published.
const Latest = "https://github.com/stochasticparty/pandemonium/releases/latest/download"

func assetName() string {
	name := fmt.Sprintf("pandemonium_%s_%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func download(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not download %s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 200<<20))
}

// Install replaces the program at path with the latest release, after checking it against the published checksum.
func Install(ctx context.Context, base, path string, out io.Writer) error {
	sums, err := download(ctx, base+"/checksums.txt")
	if err != nil {
		return err
	}
	var expected string
	for line := range strings.Lines(string(sums)) {
		if fields := strings.Fields(line); len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == assetName() {
			expected = fields[0]
		}
	}
	if expected == "" {
		return errors.New("There is no release for " + runtime.GOOS + "/" + runtime.GOARCH)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	if digest(current) == expected {
		fmt.Fprintf(out, "Pandemonium %s is the latest version.\n", version.Current)
		return nil
	}
	data, err := download(ctx, base+"/"+assetName())
	if err != nil {
		return err
	}
	if digest(data) != expected {
		return errors.New("The download does not match its checksum. Nothing was changed.")
	}
	// Written beside the program so that the final rename is atomic.
	pattern := "pandemonium-update-*"
	if runtime.GOOS == "windows" {
		pattern += ".exe"
	}
	file, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close(), os.Chmod(file.Name(), 0o755)); err != nil {
		return err
	}
	reported, err := exec.CommandContext(ctx, file.Name(), "version").Output()
	if err != nil {
		return fmt.Errorf("The new version does not run here. Nothing was changed. %w", err)
	}
	if runtime.GOOS == "windows" {
		// A running program cannot be replaced on Windows, but it can be moved aside. Several older ones may still be
		// running, so each gets its own name. Those that have ended are removed.
		leftovers, _ := filepath.Glob(path + ".old*")
		for _, leftover := range leftovers {
			os.Remove(leftover)
		}
		old := fmt.Sprintf("%s.old-%d", path, time.Now().UnixNano())
		if err := os.Rename(path, old); err != nil {
			return err
		}
		if err := os.Rename(file.Name(), path); err != nil {
			return errors.Join(err, os.Rename(old, path))
		}
	} else if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	fmt.Fprintf(out, "Updated from %s to %s. Start a new agent session to use it.\n", version.Current, strings.TrimSpace(string(reported)))
	return nil
}
