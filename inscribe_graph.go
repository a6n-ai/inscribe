package inscribe

import "github.com/a6n-ai/inscribe/internal/store"

// GraphSymbol is a top-level declaration of a project file.
type GraphSymbol struct {
	Name, Kind, Path string
	Line             int
}

// GraphView is one file's place in the project's code graph.
type GraphView struct {
	Path, Lang string
	Symbols    []GraphSymbol
	Imports    []string // project files it imports
	ImportedBy []string // project files that import it
	Memories   []Memory // active memories attached to it
}

const graphViewCap = 30

// GraphBuilt reports whether a graph has been built for project.
func (h *Inscribe) GraphBuilt(project string) (bool, error) {
	c, err := h.store.GraphCounts(project)
	return c.Files > 0, err
}

// GraphFile returns a file's symbols, imports, importers and attached memories, or nil when the
// graph has no such file. Lists are capped at 30 entries.
func (h *Inscribe) GraphFile(project, path string) (*GraphView, error) {
	n, ok, err := h.store.NodeByPath(project, path)
	if err != nil || !ok {
		return nil, err
	}
	v := &GraphView{Path: n.Path, Lang: n.Lang}
	syms, err := h.store.Symbols(project, path)
	if err != nil {
		return nil, err
	}
	for _, s := range syms[:min(len(syms), graphViewCap)] {
		v.Symbols = append(v.Symbols, GraphSymbol{Name: s.Name, Kind: s.Sub, Path: s.Path, Line: s.Line})
	}
	for _, in := range []struct {
		incoming bool
		into     *[]string
	}{{false, &v.Imports}, {true, &v.ImportedBy}} {
		ns, err := h.store.Neighbors(n.ID, store.EdgeImports, in.incoming)
		if err != nil {
			return nil, err
		}
		for _, x := range ns[:min(len(ns), graphViewCap)] {
			*in.into = append(*in.into, x.Path)
		}
	}
	if v.Memories, err = h.store.MemoriesOnNode(n.ID, 10); err != nil {
		return nil, err
	}
	return v, nil
}

// GraphDefinitions returns where project declares a top-level symbol called name.
func (h *Inscribe) GraphDefinitions(project, name string) ([]GraphSymbol, error) {
	ns, err := h.store.FindSymbols(project, name, graphViewCap)
	if err != nil {
		return nil, err
	}
	out := make([]GraphSymbol, 0, len(ns))
	for _, s := range ns {
		out = append(out, GraphSymbol{Name: s.Name, Kind: s.Sub, Path: s.Path, Line: s.Line})
	}
	return out, nil
}
