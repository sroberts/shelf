package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func dictEnv(t *testing.T) ([]string, string) {
	t.Helper()
	root := t.TempDir()
	env := []string{
		"OUTPOST_STORAGE_DIR=", // a relative or empty value is ignored
		"HOME=" + root,
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_DATA_HOME=" + filepath.Join(root, "data"),
		"XDG_STATE_HOME=" + filepath.Join(root, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
	}
	return env, filepath.Join(root, "data", "shelf", "dict", "wordnet")
}

func TestE2EDefine(t *testing.T) {
	env, dir := dictEnv(t)

	stdout, _, code := runShelfWithEnv(t, env, "dict", "path")
	if code != 0 || strings.TrimSpace(stdout) != dir {
		t.Fatalf("dict path = %q (exit %d), want %s", stdout, code, dir)
	}

	_, stderr, code := runShelfWithEnv(t, env, "define", "geese")
	if code != 1 || !strings.Contains(stderr, "shelf dict install") {
		t.Errorf("define without a dictionary: exit %d, stderr %q", code, stderr)
	}

	// Stand the fixture in for a downloaded install.
	src := filepath.Join("..", "..", "internal", "dict", "testdata", "wordnet")
	ents, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stdout, stderr, code = runShelfWithEnv(t, env, "define", "geese")
	if code != 0 || !strings.Contains(stdout, "goose (noun)") || !strings.Contains(stdout, "Open English WordNet") {
		t.Errorf("define geese: exit %d\n%s%s", code, stdout, stderr)
	}

	// Several arguments are one phrase.
	stdout, _, code = runShelfWithEnv(t, env, "define", "ice", "creams", "--json")
	if code != 0 {
		t.Fatalf("define --json exit %d", code)
	}
	var got struct {
		Word    string `json:"word"`
		Bases   []string
		Source  string
		Entries []struct {
			POS    string `json:"pos"`
			Senses []struct {
				Examples []string
			}
		}
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("define --json: %v\n%s", err, stdout)
	}
	if got.Word != "ice creams" || len(got.Bases) != 1 || got.Bases[0] != "ice cream" ||
		got.Source == "" || len(got.Entries) != 1 || len(got.Entries[0].Senses[0].Examples) != 2 {
		t.Errorf("define --json = %+v", got)
	}

	stdout, _, code = runShelfWithEnv(t, env, "define", "zzz", "--json")
	if code != 1 || !strings.Contains(stdout, `"entries":[]`) {
		t.Errorf("define unknown --json: exit %d, %s", code, stdout)
	}
}
