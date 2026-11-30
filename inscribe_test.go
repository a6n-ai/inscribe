package inscribe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/a6n-ai/inscribe/internal/graph"
	"github.com/a6n-ai/inscribe/internal/recall"
	"github.com/a6n-ai/inscribe/internal/store"
	"github.com/a6n-ai/inscribe/model"
)

func TestInscribeRememberWhyForget(t *testing.T) {
	ctx := context.Background()
	h, err := Open(Options{Home: t.TempDir(), Caller: "inscribe"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	id, err := h.Remember(ctx, "deploys go through make deploy", model.Note, model.ProjectScope, "/p")
	if err != nil || id == "" {
		t.Fatalf("Remember: id=%q err=%v", id, err)
	}
	ms, _ := h.List(ctx, store.ListFilter{Types: []model.MemoryType{model.Note}})
	if len(ms) != 1 || ms[0].ID != id {
		t.Fatalf("List = %+v", ms)
	}
	ev, err := h.Why(ctx, id)
	if err != nil || len(ev) != 1 || ev[0].Kind != model.Remembered {
		t.Fatalf("Why = %+v err=%v", ev, err)
	}
	q := recall.Query{Project: "/p", Text: "how do we deploy", Mode: recall.Prompt}
	if lines, _ := h.Recall(ctx, q); len(lines) != 1 {
		t.Fatalf("Recall before forget = %+v", lines)
	}
	if err := h.Forget(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if lines, _ := h.Recall(ctx, q); len(lines) != 0 {
		t.Fatalf("Recall after forget = %+v", lines)
	}
	if err := h.Forget(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if ms, _ := h.List(ctx, store.ListFilter{}); len(ms) != 0 {
		t.Fatalf("purged memory still listed: %+v", ms)
	}
}

func TestRememberStoresWhyAndFiles(t *testing.T) {
	ctx := context.Background()
	h, err := Open(Options{Home: t.TempDir(), Caller: "inscribe"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	id, err := h.Remember(ctx, "barrel flags give 1% on Turbopack", model.Decision, model.ProjectScope, "/p",
		WithWhy("measured on the tiffin-grab build"), WithFiles([]string{"next.config.ts"}))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := h.Remember(ctx, "plain note", model.Note, model.ProjectScope, "/p")
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := h.List(ctx, store.ListFilter{})
	for _, m := range ms {
		switch m.ID {
		case id:
			files, _ := m.Body["files"].([]any)
			if m.Body["why"] != "measured on the tiffin-grab build" || len(files) != 1 || files[0] != "next.config.ts" || m.Text != "barrel flags give 1% on Turbopack" {
				t.Fatalf("lesson = %+v text %q", m.Body, m.Text)
			}
		case plain:
			if _, ok := m.Body["why"]; ok {
				t.Fatalf("plain note has a why: %+v", m.Body)
			}
			if _, ok := m.Body["files"]; ok {
				t.Fatalf("plain note has files: %+v", m.Body)
			}
		}
	}
}

func TestRememberLinksFilesToTheGraph(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}
	h, err := Open(Options{Home: t.TempDir(), Caller: "inscribe", Project: root})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if _, err := graph.Build(ctx, h.store, root); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Remember(ctx, "a.go is the entry point", model.Decision, model.ProjectScope, root, WithFiles([]string{"a.go"})); err != nil {
		t.Fatal(err)
	}
	if c, _ := h.store.GraphCounts(root); c.Linked != 1 {
		t.Fatalf("counts = %+v, want the lesson linked to a.go", c)
	}
	if _, err := h.Remember(ctx, "unlinked global tip", model.Preference, model.Global, "", WithFiles([]string{"a.go"})); err != nil {
		t.Fatal(err)
	}
	if c, _ := h.store.GraphCounts(root); c.Linked != 1 {
		t.Fatalf("a global memory was linked to a project file: %+v", c)
	}
}

func TestQueryEvents(t *testing.T) {
	ctx := context.Background()
	h, err := Open(Options{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	for i, k := range []model.EventKind{model.Prompt, model.TurnEnd, model.Prompt} {
		if err := h.Capture(ctx, Event{TS: int64(i + 1), Agent: "a", Session: "s", Project: "/p", Kind: k, PromptText: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := h.QueryEvents(ctx, EventFilter{Session: "s", Kinds: []model.EventKind{model.Prompt}})
	if err != nil || len(evs) != 2 {
		t.Fatalf("QueryEvents = %d (%v), want 2", len(evs), err)
	}
}

func TestBadProjectConfigIgnored(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	file := filepath.Join(proj, ".inscribe.toml")
	for _, body := range []string{"this is [not toml", "[scrub]\npatterns = [\"(\"]\n"} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		h, err := Open(Options{Home: home, Project: proj})
		if err != nil {
			t.Fatalf("Open with project config %q: %v", body, err)
		}
		_ = h.Close()
	}
	logged, err := os.ReadFile(filepath.Join(home, "inscribe.log"))
	if err != nil || !strings.Contains(string(logged), file) {
		t.Fatalf("inscribe.log does not warn about %s: %q (%v)", file, logged, err)
	}
}

func TestPrepareTwiceIsStable(t *testing.T) {
	h, err := Open(Options{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	e := Event{Agent: "a", Session: "s", Project: "/p", Kind: model.Prompt,
		PromptText: "export ANTHROPIC_API_KEY=sk-ant-api03-" + strings.Repeat("Q", 30) + ` {"password": "hunter2zz9"}`}
	h.Prepare(&e)
	first, redactions := e, h.pipeline.Redactions.Load()
	h.Prepare(&e)
	if e.Digest == "" || e.TS == 0 {
		t.Fatalf("Prepare left Digest=%q TS=%d", e.Digest, e.TS)
	}
	if e.Digest != first.Digest || e.TS != first.TS || e.PromptText != first.PromptText || !reflect.DeepEqual(e.Payload, first.Payload) {
		t.Fatalf("second Prepare changed the event: %+v, want %+v", e, first)
	}
	if got := h.pipeline.Redactions.Load(); got != redactions {
		t.Fatalf("second Prepare counted %d more redactions", got-redactions)
	}
	if strings.Contains(e.PromptText, "sk-ant-") {
		t.Fatalf("PromptText not scrubbed: %q", e.PromptText)
	}
}
