package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/a6n-ai/inscribe/model"
)

func graphWrite(t *testing.T, st *Store, fn func(tx *Tx) error) {
	t.Helper()
	if err := st.Write(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func fileNode(project, path string) Node {
	return Node{Project: project, Kind: NodeFile, Path: path, Lang: "go", Hash: "h-" + path}
}

func TestUpsertNodeIdempotent(t *testing.T) {
	st, _ := openTemp(t)
	var a, b int64
	graphWrite(t, st, func(tx *Tx) (err error) {
		if a, err = tx.UpsertNode(fileNode("/p", "a.go")); err != nil {
			return err
		}
		n := fileNode("/p", "a.go")
		n.Hash = "changed"
		b, err = tx.UpsertNode(n)
		return err
	})
	if a == 0 || a != b {
		t.Fatalf("ids %d and %d, want the same non-zero id", a, b)
	}
	got, ok, err := st.NodeByPath("/p", "a.go")
	if err != nil || !ok || got.Hash != "changed" || got.ID != a {
		t.Fatalf("node = %+v ok=%v err=%v", got, ok, err)
	}
	if c, _ := st.GraphCounts("/p"); c.Files != 1 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestDeleteNodesNotInRemovesEdgesAndNeverReusesIDs(t *testing.T) {
	st, _ := openTemp(t)
	var a, b, c int64
	graphWrite(t, st, func(tx *Tx) (err error) {
		a, _ = tx.UpsertNode(fileNode("/p", "a.go"))
		b, _ = tx.UpsertNode(fileNode("/p", "b.go"))
		c, _ = tx.UpsertNode(fileNode("/p", "c.go"))
		other, _ := tx.UpsertNode(fileNode("/q", "z.go"))
		if err = tx.AddEdge(a, b, EdgeImports); err != nil {
			return err
		}
		if err = tx.AddEdge(c, b, EdgeImports); err != nil {
			return err
		}
		return tx.AddEdge(other, other, EdgeImports)
	})
	var removed int
	graphWrite(t, st, func(tx *Tx) (err error) {
		removed, err = tx.DeleteNodesNotIn("/p", map[int64]bool{a: true, b: true})
		return err
	})
	if removed != 1 {
		t.Fatalf("removed %d, want 1", removed)
	}
	in, err := st.Neighbors(b, EdgeImports, true)
	if err != nil || len(in) != 1 || in[0].ID != a {
		t.Fatalf("importers of b = %+v err=%v, want only a", in, err)
	}
	if cnt, _ := st.GraphCounts("/q"); cnt.Files != 1 || cnt.Edges != 1 {
		t.Fatalf("other project touched: %+v", cnt)
	}
	var fresh int64
	graphWrite(t, st, func(tx *Tx) (err error) {
		fresh, err = tx.UpsertNode(fileNode("/p", "d.go"))
		return err
	})
	if fresh == c {
		t.Fatalf("id %d of a deleted node was reused", c)
	}
}

func TestDeletePathsRemovesFileSymbolsAndEdges(t *testing.T) {
	st, _ := openTemp(t)
	var a, b int64
	graphWrite(t, st, func(tx *Tx) error {
		a, _ = tx.UpsertNode(fileNode("/p", "a.go"))
		b, _ = tx.UpsertNode(fileNode("/p", "b.go"))
		sym, _ := tx.UpsertNode(Node{Project: "/p", Kind: NodeSymbol, Path: "b.go", Name: "B", Sub: "func"})
		if err := tx.AddEdge(b, sym, EdgeContains); err != nil {
			return err
		}
		return tx.AddEdge(a, b, EdgeImports)
	})
	var n int
	graphWrite(t, st, func(tx *Tx) (err error) {
		n, err = tx.DeletePaths("/p", []string{"b.go", "missing.go"})
		return err
	})
	c, _ := st.GraphCounts("/p")
	if n != 1 || c.Files != 1 || c.Symbols != 0 || c.Edges != 0 {
		t.Fatalf("deleted %d, counts %+v, want 1 deleted, 1 file, no symbols, no edges", n, c)
	}
	if out, _ := st.Neighbors(a, EdgeImports, false); len(out) != 0 {
		t.Fatalf("edge to a deleted file survived: %+v", out)
	}
}

func TestSymbolsFindSymbolsAndMemoriesOnNode(t *testing.T) {
	st, _ := openTemp(t)
	m1, m2 := graphMemory(t, st, "one"), graphMemory(t, st, "two")
	var a int64
	graphWrite(t, st, func(tx *Tx) error {
		a, _ = tx.UpsertNode(fileNode("/p", "a.go"))
		_, _ = tx.UpsertNode(Node{Project: "/p", Kind: NodeSymbol, Path: "a.go", Name: "Later", Sub: "func", Line: 20})
		_, _ = tx.UpsertNode(Node{Project: "/p", Kind: NodeSymbol, Path: "a.go", Name: "First", Sub: "func", Line: 3})
		_, _ = tx.UpsertNode(Node{Project: "/p", Kind: NodeSymbol, Path: "b.go", Name: "First", Sub: "type", Line: 1})
		if err := tx.LinkMemory(m1, a, LinkAppliesTo); err != nil {
			return err
		}
		return tx.LinkMemory(m2, a, LinkAppliesTo)
	})
	syms, err := st.Symbols("/p", "a.go")
	if err != nil || len(syms) != 2 || syms[0].Name != "First" || syms[1].Name != "Later" {
		t.Fatalf("symbols = %+v err=%v, want First then Later", syms, err)
	}
	defs, err := st.FindSymbols("/p", "First", 10)
	if err != nil || len(defs) != 2 || defs[0].Path != "a.go" || defs[1].Path != "b.go" {
		t.Fatalf("definitions = %+v err=%v", defs, err)
	}
	graphWrite(t, st, func(tx *Tx) error { return tx.SetStatus(m2, model.Forgotten) })
	ms, err := st.MemoriesOnNode(a, 10)
	if err != nil || len(ms) != 1 || ms[0].ID != m1 {
		t.Fatalf("memories = %+v err=%v, want only the active one", ms, err)
	}
}

func TestNeighborsDirection(t *testing.T) {
	st, _ := openTemp(t)
	var a, b int64
	graphWrite(t, st, func(tx *Tx) error {
		a, _ = tx.UpsertNode(fileNode("/p", "a.go"))
		b, _ = tx.UpsertNode(fileNode("/p", "b.go"))
		return tx.AddEdge(a, b, EdgeImports)
	})
	out, _ := st.Neighbors(a, EdgeImports, false)
	in, _ := st.Neighbors(a, EdgeImports, true)
	if len(out) != 1 || out[0].ID != b || len(in) != 0 {
		t.Fatalf("out=%+v in=%+v", out, in)
	}
}

func graphMemory(t *testing.T, st *Store, key string) string {
	t.Helper()
	return upsertOne(t, st, &model.Memory{Type: model.Note, ScopeKind: model.ProjectScope, Scope: "/p", Key: key,
		Body: map[string]any{}, Text: key, Confidence: 0.9, Status: model.Active, FirstSeen: 1, LastSeen: 1})
}

func TestMemoryLinksFollowMemoryDeletionAndReportDanglingNodes(t *testing.T) {
	st, _ := openTemp(t)
	m1, m2 := graphMemory(t, st, "one"), graphMemory(t, st, "two")
	var a int64
	graphWrite(t, st, func(tx *Tx) (err error) {
		a, _ = tx.UpsertNode(fileNode("/p", "a.go"))
		if err = tx.LinkMemory(m1, a, LinkAppliesTo); err != nil {
			return err
		}
		if err = tx.LinkMemory(m1, a, LinkAppliesTo); err != nil {
			return err
		}
		return tx.LinkMemories(m2, m1, LinkSupersedes)
	})
	if c, _ := st.GraphCounts("/p"); c.Linked != 1 || c.Dangling != 0 {
		t.Fatalf("counts = %+v", c)
	}
	graphWrite(t, st, func(tx *Tx) error {
		_, err := tx.DeleteNodesNotIn("/p", map[int64]bool{})
		return err
	})
	if c, _ := st.GraphCounts("/p"); c.Dangling != 1 {
		t.Fatalf("a link to a removed file must stay and be reported: %+v", c)
	}
	graphWrite(t, st, func(tx *Tx) error { return tx.DeleteMemory(m1) })
	var links, nodes int
	if err := st.db.QueryRow(`SELECT (SELECT COUNT(*) FROM memory_links), (SELECT COUNT(*) FROM memory_nodes)`).Scan(&links, &nodes); err != nil {
		t.Fatal(err)
	}
	if links != 0 || nodes != 0 {
		t.Fatalf("rows left after the memory was deleted: links=%d nodes=%d", links, nodes)
	}
}

func supersedeLinks(t *testing.T, st *Store) []string {
	t.Helper()
	rows, err := st.db.Query(`SELECT src || '>' || dst FROM memory_links WHERE kind = 'supersedes' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestSupersedeWritesLinkAndUndoRemovesIt(t *testing.T) {
	st, _ := openTemp(t)
	old, keep := graphMemory(t, st, "old"), graphMemory(t, st, "keep")
	m, err := st.GetMemory(old)
	if err != nil {
		t.Fatal(err)
	}
	m.Status, m.SupersededBy = model.Superseded, keep
	graphWrite(t, st, func(tx *Tx) error { return tx.PutMemory(m) })
	if got := supersedeLinks(t, st); len(got) != 1 || got[0] != keep+">"+old {
		t.Fatalf("links = %v, want %s>%s", got, keep, old)
	}
	m.Status, m.SupersededBy = model.Active, ""
	graphWrite(t, st, func(tx *Tx) error { return tx.PutMemory(m) })
	if got := supersedeLinks(t, st); len(got) != 0 {
		t.Fatalf("undo left links %v", got)
	}
}

func TestMigration0012BackfillsSupersededBy(t *testing.T) {
	path := openAtVersion(t, 11)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memories(id, type, scope_kind, scope, key, body, text, terms, count, confidence, status, superseded_by, first_seen, last_seen)
		VALUES ('m_old', 'note', 'project', '/p', 'old', '{}', 'old', '', 1, 0.5, 'superseded', 'm_new', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	st, err := Open(path, false)
	if err != nil {
		t.Fatalf("Open at v11: %v", err)
	}
	defer func() { _ = st.Close() }()
	if got := supersedeLinks(t, st); len(got) != 1 || got[0] != "m_new>m_old" {
		t.Fatalf("backfilled links = %v", got)
	}
	if _, err := st.db.Exec(`INSERT INTO memories(id, type, scope_kind, scope, key, body, text, terms, count, confidence, status, superseded_by, first_seen, last_seen)
		VALUES ('m_b', 'note', 'project', '/p', 'b', '{}', 'b', '', 1, 0.5, 'superseded', 'm_c', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if got := supersedeLinks(t, st); len(got) != 2 {
		t.Fatalf("an inserted superseded row made no link: %v", got)
	}
}

func TestMigration0012AppliesOnV11(t *testing.T) {
	path := openAtVersion(t, 11)
	st, err := Open(path, false)
	if err != nil {
		t.Fatalf("Open at v11: %v", err)
	}
	defer func() { _ = st.Close() }()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('graph_nodes','graph_edges','memory_nodes','memory_links')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("graph tables = %d err=%v, want 4", n, err)
	}
}
