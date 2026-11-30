package graph

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return root
}

func put(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func paths(w Walked) []string {
	var out []string
	for _, f := range w.Files {
		out = append(out, f.Path)
	}
	return out
}

func TestWalkSkipsNestedWorktree(t *testing.T) {
	root := gitRepo(t)
	put(t, root, "a.go", "package a\n")
	put(t, root, "pkg/b.go", "package pkg\n")
	put(t, root, ".claude/worktrees/x/.git", "gitdir: /elsewhere\n")
	put(t, root, ".claude/worktrees/x/c.go", "package c\n")
	nested := filepath.Join(root, "vendor-repo")
	if out, err := exec.Command("git", "init", "-q", nested).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	put(t, root, "vendor-repo/d.go", "package d\n")
	w, err := Walk(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := paths(w), []string{"a.go", "pkg/b.go"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestWalkSkipsBinaryOversizeAndGenerated(t *testing.T) {
	root := gitRepo(t)
	put(t, root, "a.go", "package a\n")
	put(t, root, "blob.dat", "ab\x00cd")
	put(t, root, "huge.txt", strings.Repeat("x", MaxFileBytes+1))
	put(t, root, "app.min.js", "var a=1;")
	w, err := Walk(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(w); !slices.Equal(got, []string{"a.go"}) || w.Skipped != 3 {
		t.Fatalf("paths = %v skipped = %d, want [a.go] and 3", got, w.Skipped)
	}
}

func TestWalkNotGit(t *testing.T) {
	if _, err := Walk(t.TempDir()); !errors.Is(err, ErrNotGit) {
		t.Fatalf("err = %v, want ErrNotGit", err)
	}
}

func TestWalkIgnoresGitignoredAndSymlinks(t *testing.T) {
	root := gitRepo(t)
	put(t, root, ".gitignore", "ignored.go\n")
	put(t, root, "a.go", "package a\n")
	put(t, root, "ignored.go", "package i\n")
	if err := os.Symlink(filepath.Join(root, "a.go"), filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	w, err := Walk(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := paths(w), []string{".gitignore", "a.go"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestWalkHashTracksContent(t *testing.T) {
	root := gitRepo(t)
	put(t, root, "a.go", "package a\n")
	put(t, root, "b.go", "package a\n")
	first, _ := Walk(root)
	if first.Files[0].Hash == "" || first.Files[0].Hash != first.Files[1].Hash {
		t.Fatalf("equal content must hash equal: %+v", first.Files)
	}
	put(t, root, "a.go", "package changed\n")
	second, _ := Walk(root)
	if bytes.Equal([]byte(second.Files[0].Hash), []byte(first.Files[0].Hash)) || second.Files[1].Hash != first.Files[1].Hash {
		t.Fatalf("hash did not track the edit: %+v then %+v", first.Files, second.Files)
	}
}

func TestWalkCapsFileCount(t *testing.T) {
	root := gitRepo(t)
	for _, n := range []string{"1.go", "2.go", "3.go", "4.go", "5.go"} {
		put(t, root, n, "package a\n")
	}
	old := maxFiles
	maxFiles = 3
	defer func() { maxFiles = old }()
	w, err := Walk(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Files) != 3 || w.Skipped != 2 {
		t.Fatalf("files = %d skipped = %d, want 3 and 2", len(w.Files), w.Skipped)
	}
}
