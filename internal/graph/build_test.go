package graph

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/a6n-ai/inscribe/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "home", "inscribe.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// project is a small repo: a TS app importing a sibling and a directory index, and a Go module.
func project(t *testing.T) string {
	root := gitRepo(t)
	put(t, root, "src/a.ts", "import { b } from \"./b\";\nimport c from \"./c\";\nexport function A() {}\n")
	put(t, root, "src/b.ts", "export const b = 1;\n")
	put(t, root, "src/c/index.ts", "export default class C {}\n")
	put(t, root, "go.mod", "module example.com/m\n\ngo 1.22\n")
	put(t, root, "app/app.go", "package app\n\nimport \"example.com/m/lib\"\n\nfunc Run() { lib.Do() }\n")
	put(t, root, "lib/lib.go", "package lib\n\nfunc Do() {}\n")
	put(t, root, "lib/lib_test.go", "package lib\n\nimport \"testing\"\n\nfunc TestDo(t *testing.T) {}\n")
	return root
}

func build(t *testing.T, st *store.Store, root string) Stats {
	t.Helper()
	s, err := Build(context.Background(), st, root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func importsOf(t *testing.T, st *store.Store, root, path string) []string {
	t.Helper()
	n, ok, err := st.NodeByPath(root, path)
	if err != nil || !ok {
		t.Fatalf("no node for %s: %v", path, err)
	}
	out, err := st.Neighbors(n.ID, store.EdgeImports, false)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, o := range out {
		paths = append(paths, o.Path)
	}
	return paths
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBuildCreatesFilesSymbolsAndImportEdges(t *testing.T) {
	root, st := project(t), openStore(t)
	s := build(t, st, root)
	if s.Files != 7 || s.Symbols < 5 || s.Reparsed != 6 {
		t.Fatalf("stats = %+v", s)
	}
	if got := importsOf(t, st, root, "src/a.ts"); !eq(got, []string{"src/b.ts", "src/c/index.ts"}) {
		t.Fatalf("a.ts imports %v", got)
	}
	// A Go import names a package: the edge goes to its non-test files.
	if got := importsOf(t, st, root, "app/app.go"); !eq(got, []string{"lib/lib.go"}) {
		t.Fatalf("app.go imports %v", got)
	}
}

func TestSecondBuildReparsesNothing(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	if s := build(t, st, root); s.Reparsed != 0 || s.Removed != 0 {
		t.Fatalf("second build = %+v, want nothing reparsed", s)
	}
}

func TestEditedFileReparsedOnly(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	put(t, root, "src/b.ts", "export const b = 1;\nexport function more() {}\n")
	s := build(t, st, root)
	if s.Reparsed != 1 {
		t.Fatalf("reparsed %d, want 1", s.Reparsed)
	}
	if got := importsOf(t, st, root, "src/a.ts"); len(got) != 2 {
		t.Fatalf("edge lost on an unrelated edit: %v", got)
	}
	if c, _ := st.GraphCounts(root); c.Symbols < 6 {
		t.Fatalf("new symbol missing: %+v", c)
	}
}

func TestRemovedImportDropsEdge(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	put(t, root, "src/a.ts", "import c from \"./c\";\nexport function A() {}\n")
	build(t, st, root)
	if got := importsOf(t, st, root, "src/a.ts"); !eq(got, []string{"src/c/index.ts"}) {
		t.Fatalf("a.ts imports %v", got)
	}
}

func TestDeletedFileRemovesNodeAndEdges(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	if err := os.Remove(filepath.Join(root, "src", "b.ts")); err != nil {
		t.Fatal(err)
	}
	s := build(t, st, root)
	if s.Removed != 1 {
		t.Fatalf("removed %d, want 1", s.Removed)
	}
	if _, ok, _ := st.NodeByPath(root, "src/b.ts"); ok {
		t.Fatal("deleted file still has a node")
	}
	if got := importsOf(t, st, root, "src/a.ts"); !eq(got, []string{"src/c/index.ts"}) {
		t.Fatalf("a.ts imports %v", got)
	}
}

func TestNewFileResolvesExistingImporter(t *testing.T) {
	root, st := project(t), openStore(t)
	put(t, root, "src/d.ts", "import x from \"./later\";\n")
	build(t, st, root)
	if got := importsOf(t, st, root, "src/d.ts"); len(got) != 0 {
		t.Fatalf("unresolved import made an edge: %v", got)
	}
	put(t, root, "src/later.ts", "export default 1;\n")
	build(t, st, root)
	if got := importsOf(t, st, root, "src/d.ts"); !eq(got, []string{"src/later.ts"}) {
		t.Fatalf("d.ts imports %v after the file appeared", got)
	}
}

func TestAliasAndPackageImportsAreNotErrors(t *testing.T) {
	root, st := gitRepo(t), openStore(t)
	put(t, root, "a.ts", "import x from \"@/lib/x\";\nimport y from \"react\";\n")
	if s := build(t, st, root); s.Files != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if got := importsOf(t, st, root, "a.ts"); len(got) != 0 {
		t.Fatalf("edges %v, want none", got)
	}
}

func TestBuildNotGitWritesNothing(t *testing.T) {
	st, dir := openStore(t), t.TempDir()
	if _, err := Build(context.Background(), st, dir); !errors.Is(err, ErrNotGit) {
		t.Fatalf("err = %v, want ErrNotGit", err)
	}
	if c, _ := st.GraphCounts(dir); c.Files != 0 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestBuildStopsOnCancelledContext(t *testing.T) {
	root, st := project(t), openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, st, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
