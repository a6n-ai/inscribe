// Package graph builds a local code graph of one git project: files, their symbols and imports.
package graph

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// MaxFileBytes is the largest file the graph reads.
	MaxFileBytes = 512 << 10
	sniffBytes   = 8 << 10
)

// maxFiles caps one project's files; a variable so a test can lower it.
var maxFiles = 20000

// ErrNotGit means the directory is not inside a git repository, so there is no graph to build.
var ErrNotGit = errors.New("graph: not a git repository")

// generated names files that are build output or lockfiles: big, never read by a person.
var generated = []string{".min.js", ".min.css", ".map", ".lock", "-lock.json", "-lock.yaml"}

// File is one readable file of the project.
type File struct {
	Path string // slash separated, relative to the project root
	Size int64
	Hash string // sha256 of the content
}

// Walked is the files of a project and how many were skipped (binary, over a cap, generated).
type Walked struct {
	Files   []File
	Skipped int
}

// Walk lists the tracked and untracked, non-ignored regular files of the git project at root.
// Nested repositories and worktrees are their own projects and are left out; so are symlinks.
func Walk(root string) (Walked, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z").Output() //nolint:gosec // G204: fixed git arguments; root is the project directory
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) || errors.Is(err, exec.ErrNotFound) {
			return Walked{}, ErrNotGit
		}
		return Walked{}, fmt.Errorf("graph: git ls-files: %w", err)
	}
	var names []string
	for _, n := range strings.Split(string(out), "\x00") {
		// A nested repository or worktree is listed as "dir/".
		if n != "" && !strings.HasSuffix(n, "/") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	nested := map[string]bool{}
	var w Walked
	for _, n := range names {
		if inNestedProject(root, n, nested) {
			continue
		}
		if len(w.Files) >= maxFiles {
			w.Skipped++
			continue
		}
		f, ok, err := readFile(root, n)
		if err != nil {
			return Walked{}, err
		}
		if !ok {
			w.Skipped++
			continue
		}
		w.Files = append(w.Files, f)
	}
	return w, nil
}

// inNestedProject reports whether a file sits under a directory (below root) that has its own
// .git entry: another project, whether or not git recognizes it. Git never lists .git itself,
// so this looks on disk; seen memoizes the answer per directory.
func inNestedProject(root, rel string, seen map[string]bool) bool {
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir == "." {
		return false
	}
	if v, ok := seen[dir]; ok {
		return v
	}
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(dir), ".git"))
	nested := err == nil || inNestedProject(root, dir, seen)
	seen[dir] = nested
	return nested
}

// readFile returns the file at root/rel, or false when it is not a regular, text, in-size file.
// A file that vanishes between the listing and the read is skipped, not an error.
func readFile(root, rel string) (File, bool, error) {
	for _, s := range generated {
		if strings.HasSuffix(rel, s) {
			return File{}, false, nil
		}
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if err != nil {
		return File{}, false, nil
	}
	if !info.Mode().IsRegular() || info.Size() > MaxFileBytes {
		return File{}, false, nil
	}
	b, err := os.ReadFile(p) //nolint:gosec // G304: a file git listed under the project root, checked regular and not a symlink above
	if err != nil {
		return File{}, false, nil
	}
	if bytes.IndexByte(b[:min(len(b), sniffBytes)], 0) >= 0 {
		return File{}, false, nil
	}
	sum := sha256.Sum256(b)
	return File{Path: rel, Size: info.Size(), Hash: hex.EncodeToString(sum[:])}, true, nil
}
