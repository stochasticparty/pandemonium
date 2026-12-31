package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, got, want T, about ...string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s\n got %v\nwant %v", strings.Join(about, " "), got, want)
	}
}

func fails(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("expected an error containing %q, got %v", part, err)
	}
}

// release serves a stand-in for the published files.
func release(t *testing.T, files map[string]string) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]; ok {
			w.Write([]byte(body))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func checksum(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

const newProgram = "#!/bin/sh\necho 0.4.0\n"

func TestUpdateChecksWhatItInstalls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in program is a shell script")
	}
	t.Parallel()
	path := filepath.Join(t.TempDir(), "pandemonium")
	reset := func() { check(t, os.WriteFile(path, []byte("old"), 0o755)) }
	content := func() string {
		data, err := os.ReadFile(path)
		check(t, err)
		return string(data)
	}
	sums := func(data string) string { return checksum(data) + "  " + assetName() + "\n" }
	var out bytes.Buffer

	reset()
	good := release(t, map[string]string{"checksums.txt": sums(newProgram), assetName(): newProgram})
	check(t, Install(t.Context(), good, path, &out))
	equal(t, content(), newProgram)
	equal(t, strings.Contains(out.String(), "to 0.4.0"), true)
	check(t, Install(t.Context(), good, path, &out))
	equal(t, strings.Contains(out.String(), "is the latest version"), true)

	for want, files := range map[string]map[string]string{
		"does not match its checksum": {"checksums.txt": sums(newProgram), assetName(): "tampered"},
		"does not run here":           {"checksums.txt": sums("broken"), assetName(): "broken"},
		"no release for":              {"checksums.txt": "abc  other\n"},
		"404":                         {},
	} {
		reset()
		fails(t, Install(t.Context(), release(t, files), path, &out), want)
		equal(t, content(), "old")
		left, err := os.ReadDir(filepath.Dir(path))
		check(t, err)
		equal(t, len(left), 1, "nothing is left behind")
	}
}

func TestInstallScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.ps1 covers Windows")
	}
	t.Parallel()
	install := func(files map[string]string) (string, string, error) {
		home := t.TempDir()
		cmd := exec.Command("sh", "../../install.sh")
		cmd.Env = append(os.Environ(), "HOME="+home, "PANDEMONIUM_BIN=", "PANDEMONIUM_DOWNLOAD="+release(t, files))
		out, err := cmd.CombinedOutput()
		return filepath.Join(home, ".local", "bin", "pandemonium"), string(out), err
	}
	sums := checksum("other") + "  other\n" + checksum(newProgram) + "  " + assetName() + "\n"
	path, out, err := install(map[string]string{"checksums.txt": sums, assetName(): newProgram})
	if err != nil {
		t.Fatal(out)
	}
	installed, err := exec.Command(path).Output()
	check(t, err)
	equal(t, string(installed), "0.4.0\n")
	equal(t, strings.Contains(out, "PATH"), true, out)

	path, out, err = install(map[string]string{"checksums.txt": sums, assetName(): "tampered"})
	equal(t, err != nil && strings.Contains(out, "checksum"), true, out)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a download with a wrong checksum was installed")
	}
}
