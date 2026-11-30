package store

import (
	"database/sql"
	"errors"
	"time"

	"github.com/a6n-ai/inscribe/model"
)

// Node kinds, edge kinds and memory link kinds of the graph.
const (
	NodeFile   = "file"
	NodeSymbol = "symbol"

	EdgeImports  = "imports"
	EdgeContains = "contains"

	LinkAppliesTo  = "applies_to"
	LinkSupersedes = "supersedes"
	LinkRelates    = "relates"
)

// Node is a file or a symbol of one project's code graph. A symbol shares its file's Path.
type Node struct {
	ID                                   int64
	Project, Kind, Path, Name, Sub, Lang string
	Hash                                 string
	Line                                 int
}

// GraphCounts summarizes one project's graph. Edges counts import edges. Linked counts
// memories tied to a node; Dangling counts such links whose node is gone (a deleted or renamed file).
type GraphCounts struct {
	Files, Symbols, Edges, Linked, Dangling int
}

// UpsertNode inserts a node or updates the one with the same project, kind, path and name.
func (t *Tx) UpsertNode(n Node) (int64, error) {
	if _, err := t.tx.Exec(`INSERT INTO graph_nodes(project, kind, path, name, sub, lang, hash, line, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project, kind, path, name) DO UPDATE SET sub = excluded.sub, lang = excluded.lang, hash = excluded.hash, line = excluded.line, updated_at = excluded.updated_at`,
		n.Project, n.Kind, n.Path, n.Name, n.Sub, n.Lang, n.Hash, n.Line, time.Now().UnixMilli()); err != nil {
		return 0, err
	}
	var id int64
	err := t.tx.QueryRow(`SELECT id FROM graph_nodes WHERE project = ? AND kind = ? AND path = ? AND name = ?`, n.Project, n.Kind, n.Path, n.Name).Scan(&id)
	return id, err
}

// AddEdge records src -> dst of the given kind; a repeat is a no-op.
func (t *Tx) AddEdge(src, dst int64, kind string) error {
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO graph_edges(src, dst, kind) VALUES (?, ?, ?)`, src, dst, kind)
	return err
}

// ClearEdgesFrom removes the outgoing edges of the given kind from the nodes under one path,
// so a re-parsed file does not keep imports it no longer has.
func (t *Tx) ClearEdgesFrom(project, path, kind string) error {
	_, err := t.tx.Exec(`DELETE FROM graph_edges WHERE kind = ? AND src IN (SELECT id FROM graph_nodes WHERE project = ? AND path = ?)`, kind, project, path)
	return err
}

// DeletePaths removes the nodes (the file and its symbols) at the given paths, with their edges,
// and returns how many file nodes went. Memory links to them stay, like DeleteNodesNotIn.
func (t *Tx) DeletePaths(project string, paths []string) (int, error) {
	files := 0
	for _, p := range paths {
		var n int
		if err := t.tx.QueryRow(`SELECT COUNT(*) FROM graph_nodes WHERE project = ? AND path = ? AND kind = ?`, project, p, NodeFile).Scan(&n); err != nil {
			return 0, err
		}
		files += n
		if _, err := t.tx.Exec(`DELETE FROM graph_edges WHERE src IN (SELECT id FROM graph_nodes WHERE project = ? AND path = ?) OR dst IN (SELECT id FROM graph_nodes WHERE project = ? AND path = ?)`, project, p, project, p); err != nil {
			return 0, err
		}
		if _, err := t.tx.Exec(`DELETE FROM graph_nodes WHERE project = ? AND path = ?`, project, p); err != nil {
			return 0, err
		}
	}
	return files, nil
}

// DeleteSymbolsNotIn removes the symbol nodes under a file path that are not in keep.
func (t *Tx) DeleteSymbolsNotIn(project, path string, keep map[int64]bool) (int, error) {
	return t.deleteNodes(`SELECT id FROM graph_nodes WHERE project = ? AND path = ? AND kind = ?`, keep, project, path, NodeSymbol)
}

// DeleteNodesNotIn removes the project's nodes that are not in keep, with their edges.
// Memory links to them stay, so they can be reported; node ids are never reused.
func (t *Tx) DeleteNodesNotIn(project string, keep map[int64]bool) (int, error) {
	return t.deleteNodes(`SELECT id FROM graph_nodes WHERE project = ?`, keep, project)
}

func (t *Tx) deleteNodes(query string, keep map[int64]bool, args ...any) (int, error) {
	rows, err := t.tx.Query(query, args...)
	if err != nil {
		return 0, err
	}
	var drop []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if !keep[id] {
			drop = append(drop, id)
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range drop {
		if _, err := t.tx.Exec(`DELETE FROM graph_edges WHERE src = ? OR dst = ?`, id, id); err != nil {
			return 0, err
		}
		if _, err := t.tx.Exec(`DELETE FROM graph_nodes WHERE id = ?`, id); err != nil {
			return 0, err
		}
	}
	return len(drop), nil
}

// LinkMemory ties a memory to a node; a repeat is a no-op.
func (t *Tx) LinkMemory(memoryID string, node int64, kind string) error {
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO memory_nodes(memory_id, node_id, kind) VALUES (?, ?, ?)`, memoryID, node, kind)
	return err
}

// LinkMemories relates two memories; a repeat is a no-op.
func (t *Tx) LinkMemories(src, dst, kind string) error {
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO memory_links(src, dst, kind) VALUES (?, ?, ?)`, src, dst, kind)
	return err
}

// NodeByPath returns a project's file node for a path.
func (s *Store) NodeByPath(project, path string) (Node, bool, error) {
	var n Node
	err := s.db.QueryRow(`SELECT id, project, kind, path, name, sub, lang, hash, line FROM graph_nodes WHERE project = ? AND kind = ? AND path = ? AND name = ''`,
		project, NodeFile, path).Scan(&n.ID, &n.Project, &n.Kind, &n.Path, &n.Name, &n.Sub, &n.Lang, &n.Hash, &n.Line)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, false, nil
	}
	return n, err == nil, err
}

// FileNodes returns every file node of a project.
func (s *Store) FileNodes(project string) ([]Node, error) {
	return s.nodes(`SELECT id, project, kind, path, name, sub, lang, hash, line FROM graph_nodes WHERE project = ? AND kind = ? ORDER BY path`, project, NodeFile)
}

// Neighbors returns the nodes one edge of the given kind away from node: the ones it points
// to, or with incoming set, the ones that point to it.
func (s *Store) Neighbors(node int64, kind string, incoming bool) ([]Node, error) {
	q := `SELECT n.id, n.project, n.kind, n.path, n.name, n.sub, n.lang, n.hash, n.line FROM graph_edges e JOIN graph_nodes n ON n.id = e.dst WHERE e.src = ? AND e.kind = ? ORDER BY n.path, n.name`
	if incoming {
		q = `SELECT n.id, n.project, n.kind, n.path, n.name, n.sub, n.lang, n.hash, n.line FROM graph_edges e JOIN graph_nodes n ON n.id = e.src WHERE e.dst = ? AND e.kind = ? ORDER BY n.path, n.name`
	}
	return s.nodes(q, node, kind)
}

func (s *Store) nodes(query string, args ...any) ([]Node, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Node
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.Project, &n.Kind, &n.Path, &n.Name, &n.Sub, &n.Lang, &n.Hash, &n.Line); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// GraphCounts counts a project's graph.
func (s *Store) GraphCounts(project string) (GraphCounts, error) {
	var c GraphCounts
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM graph_nodes WHERE project = ? AND kind = ?),
		(SELECT COUNT(*) FROM graph_nodes WHERE project = ? AND kind = ?),
		(SELECT COUNT(*) FROM graph_edges WHERE kind = 'imports' AND src IN (SELECT id FROM graph_nodes WHERE project = ?)),
		(SELECT COUNT(DISTINCT mn.memory_id) FROM memory_nodes mn JOIN memories m ON m.id = mn.memory_id WHERE m.scope = ?),
		(SELECT COUNT(*) FROM memory_nodes mn JOIN memories m ON m.id = mn.memory_id
			WHERE m.scope = ? AND NOT EXISTS (SELECT 1 FROM graph_nodes n WHERE n.id = mn.node_id))`,
		project, NodeFile, project, NodeSymbol, project, project, project).Scan(&c.Files, &c.Symbols, &c.Edges, &c.Linked, &c.Dangling)
	return c, err
}

// Symbols returns the symbol nodes of a file in source order.
func (s *Store) Symbols(project, path string) ([]Node, error) {
	return s.nodes(`SELECT id, project, kind, path, name, sub, lang, hash, line FROM graph_nodes WHERE project = ? AND kind = ? AND path = ? ORDER BY line, name`, project, NodeSymbol, path)
}

// FindSymbols returns up to limit symbol nodes called name, by path.
func (s *Store) FindSymbols(project, name string, limit int) ([]Node, error) {
	return s.nodes(`SELECT id, project, kind, path, name, sub, lang, hash, line FROM graph_nodes WHERE project = ? AND kind = ? AND name = ? ORDER BY path, line LIMIT ?`, project, NodeSymbol, name, limit)
}

// MemoriesOnNode returns up to limit active memories linked to a node, best confidence first.
func (s *Store) MemoriesOnNode(node int64, limit int) ([]model.Memory, error) {
	rows, err := s.db.Query(`SELECT m.id FROM memory_nodes mn JOIN memories m ON m.id = mn.memory_id
		WHERE mn.node_id = ? AND m.status = ? ORDER BY m.confidence DESC, m.id LIMIT ?`, node, string(model.Active), limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var out []model.Memory
	for _, id := range ids {
		m, err := s.GetMemory(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, nil
}
