package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a6n-ai/inscribe"
	"github.com/a6n-ai/inscribe/internal/graph"
)

func graphRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for name, body := range map[string]string{"a.ts": "import b from \"./b\";\nexport function A() {}\n", "b.ts": "export default 1;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGraphBuildThenStatus(t *testing.T) {
	home, root := t.TempDir(), graphRepo(t)
	out := runOK(t, home, "", "graph", "build", "--project", root)
	if !strings.Contains(out, "2 files") || !strings.Contains(out, "1 symbols") {
		t.Fatalf("build output: %q", out)
	}
	status := runOK(t, home, "", "graph", "status", "--project", root)
	for _, want := range []string{"2 files", "1 symbols", "1 import edges"} {
		if !strings.Contains(status, want) {
			t.Fatalf("status lacks %q:\n%s", want, status)
		}
	}
}

func TestGraphStatusBeforeBuild(t *testing.T) {
	home, root := t.TempDir(), graphRepo(t)
	if out := runOK(t, home, "", "graph", "status", "--project", root); !strings.Contains(out, "not built") {
		t.Fatalf("status: %q", out)
	}
}

func TestGraphBuildNotGitIsQuiet(t *testing.T) {
	out := runOK(t, t.TempDir(), "", "graph", "build", "--project", t.TempDir())
	if !strings.Contains(out, "not a git repository") {
		t.Fatalf("output: %q", out)
	}
}

func TestGraphAutoRespectsConfig(t *testing.T) {
	home, root := t.TempDir(), graphRepo(t)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[graph]\nauto = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runOK(t, home, "", "graph", "build", "--auto", "--project", root)
	if out := runOK(t, home, "", "graph", "status", "--project", root); !strings.Contains(out, "not built") {
		t.Fatalf("--auto built a graph although graph.auto is off: %q", out)
	}
}

func TestGraphBuildSkipsWhileLocked(t *testing.T) {
	home, root := t.TempDir(), graphRepo(t)
	release, ok, err := graph.Lock(home, root)
	if err != nil || !ok {
		t.Fatalf("lock: ok=%v err=%v", ok, err)
	}
	defer release()
	if out := runOK(t, home, "", "graph", "build", "--project", root); !strings.Contains(out, "already running") {
		t.Fatalf("output: %q", out)
	}
	if out := runOK(t, home, "", "graph", "status", "--project", root); !strings.Contains(out, "not built") {
		t.Fatalf("a locked build still wrote: %q", out)
	}
}

func TestSessionStartSpawnsGraphBuild(t *testing.T) {
	var spawned [][]string
	old := spawnDetached
	spawnDetached = func(args ...string) error {
		spawned = append(spawned, args)
		return nil
	}
	t.Cleanup(func() { spawnDetached = old })
	graphSpawns := func() (n int, args []string) {
		for _, s := range spawned {
			if s[0] == "graph" {
				n, args = n+1, s
			}
		}
		return n, args
	}
	if err := followUps("SessionStart", inscribe.Event{Agent: "claude-code", Session: "s1", Project: "/p"}, false); err != nil {
		t.Fatal(err)
	}
	if n, args := graphSpawns(); n != 1 || strings.Join(args, " ") != "graph build --auto --project /p" {
		t.Fatalf("spawned %v", spawned)
	}
	spawned = nil
	if err := followUps("SessionEnd", inscribe.Event{Agent: "claude-code", Session: "s1", Project: "/p"}, false); err != nil {
		t.Fatal(err)
	}
	if err := followUps("SessionStart", inscribe.Event{Agent: "claude-code", Session: "s2"}, false); err != nil {
		t.Fatal(err)
	}
	if n, _ := graphSpawns(); n != 0 {
		t.Fatalf("graph spawned on session end or with no project: %v", spawned)
	}
}
