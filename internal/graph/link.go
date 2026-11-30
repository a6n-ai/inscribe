package graph

import (
	"context"

	"github.com/a6n-ai/inscribe/internal/store"
	"github.com/a6n-ai/inscribe/model"
)

// LinkFiles ties a memory to the file nodes of project at the given project-relative paths and
// returns how many it is linked to. A path with no node (graph not built yet, or a file that is
// gone) is skipped, not an error: Build links it later from the memory's own body.
func LinkFiles(ctx context.Context, st *store.Store, project, memoryID string, files []string) (int, error) {
	var ids []int64
	for _, f := range files {
		n, ok, err := st.NodeByPath(project, f)
		if err != nil {
			return 0, err
		}
		if ok {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	err := st.Write(ctx, func(tx *store.Tx) error {
		for _, id := range ids {
			if err := tx.LinkMemory(memoryID, id, store.LinkAppliesTo); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}

// linkLessons links every project memory that names files in its body, so a lesson remembered
// before its files were in the graph, or after they were renamed back, finds them.
func linkLessons(ctx context.Context, st *store.Store, project string) error {
	ms, err := st.ListMemories(store.ListFilter{Project: project, Statuses: []model.Status{model.Active, model.Candidate}})
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.ScopeKind != model.ProjectScope || m.Scope != project {
			continue
		}
		var files []string
		switch l := m.Body["files"].(type) {
		case []string:
			files = l
		case []any:
			for _, x := range l {
				if s, ok := x.(string); ok {
					files = append(files, s)
				}
			}
		}
		if len(files) == 0 {
			continue
		}
		if _, err := LinkFiles(ctx, st, project, m.ID, files); err != nil {
			return err
		}
	}
	return nil
}
