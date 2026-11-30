package graph

import (
	"context"
	"testing"

	"github.com/a6n-ai/inscribe/internal/store"
	"github.com/a6n-ai/inscribe/model"
)

func lesson(t *testing.T, st *store.Store, root, key string, files []any) string {
	t.Helper()
	var id string
	err := st.Write(context.Background(), func(tx *store.Tx) error {
		ev := &model.Event{TS: 1, Agent: "cli", Session: "cli", Project: root, Kind: model.Remembered, Digest: "d-" + key}
		if _, err := tx.InsertEvent(ev); err != nil {
			return err
		}
		m, err := tx.UpsertMemory(&model.Memory{Type: model.Decision, ScopeKind: model.ProjectScope, Scope: root, Key: key,
			Body: map[string]any{"files": files}, Text: key, Confidence: 0.9, Status: model.Active, FirstSeen: 1, LastSeen: 1}, nil, ev.ID)
		if m != nil {
			id = m.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func linked(t *testing.T, st *store.Store, root string) store.GraphCounts {
	t.Helper()
	c, err := st.GraphCounts(root)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLinkFilesCreatesAppliesTo(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	id := lesson(t, st, root, "a", nil)
	n, err := LinkFiles(context.Background(), st, root, id, []string{"src/a.ts", "src/b.ts"})
	if err != nil || n != 2 {
		t.Fatalf("linked %d err %v, want 2", n, err)
	}
	if again, _ := LinkFiles(context.Background(), st, root, id, []string{"src/a.ts"}); again != 1 {
		t.Fatalf("a repeat must stay one link, got %d", again)
	}
	if c := linked(t, st, root); c.Linked != 1 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestLinkFilesUnknownPathIsSkippedNotError(t *testing.T) {
	root, st := project(t), openStore(t)
	build(t, st, root)
	id := lesson(t, st, root, "a", nil)
	n, err := LinkFiles(context.Background(), st, root, id, []string{"src/a.ts", "nope.ts"})
	if err != nil || n != 1 {
		t.Fatalf("linked %d err %v, want 1 and no error", n, err)
	}
}

func TestBuildLinksLessonsRememberedBeforeTheGraphExisted(t *testing.T) {
	root, st := project(t), openStore(t)
	lesson(t, st, root, "early", []any{"src/a.ts", "gone.ts"})
	lesson(t, st, root, "plain", nil)
	build(t, st, root)
	if c := linked(t, st, root); c.Linked != 1 || c.Dangling != 0 {
		t.Fatalf("counts = %+v, want the one lesson with files linked", c)
	}
}
