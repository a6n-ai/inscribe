package graph

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/a6n-ai/inscribe/internal/store"
)

const batchSize = 200

// Stats reports one build: the graph's size afterwards, and what the run did.
type Stats struct {
	Files, Symbols, Edges    int
	Added, Removed, Reparsed int
	Skipped                  int
}

type parsed struct {
	path    string
	lang    string
	imports []string
}

// Build brings project's graph up to date with its files. A file whose content hash is
// unchanged is not read again; when files were added, every readable file is re-read once
// so imports of the new files resolve.
func Build(ctx context.Context, st *store.Store, project string) (Stats, error) {
	var stats Stats
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	w, err := Walk(project)
	if err != nil {
		return stats, err
	}
	stats.Skipped = w.Skipped
	known, err := st.FileNodes(project)
	if err != nil {
		return stats, err
	}
	existing := make(map[string]store.Node, len(known))
	for _, n := range known {
		existing[n.Path] = n
	}
	live := make(map[string]bool, len(w.Files))
	for _, f := range w.Files {
		live[f.Path] = true
		if _, ok := existing[f.Path]; !ok {
			stats.Added++
		}
	}
	var gone []string
	for p := range existing {
		if !live[p] {
			gone = append(gone, p)
		}
	}
	if len(gone) > 0 {
		if err := st.Write(ctx, func(tx *store.Tx) (err error) {
			stats.Removed, err = tx.DeletePaths(project, gone)
			return err
		}); err != nil {
			return stats, err
		}
	}

	ids := make(map[string]int64, len(w.Files))
	for p, n := range existing {
		if live[p] {
			ids[p] = n.ID
		}
	}
	// New files can satisfy imports that were unresolved, and a tsconfig edit changes how every
	// import under it resolves: either way, unchanged files are read once more.
	reparseAll := stats.Added > 0
	for _, p := range gone {
		reparseAll = reparseAll || isConfigFile(p)
	}
	for _, f := range w.Files {
		if prev, had := existing[f.Path]; isConfigFile(f.Path) && (!had || prev.Hash != f.Hash) {
			reparseAll = true
		}
	}
	var work []File
	for _, f := range w.Files {
		prev, had := existing[f.Path]
		if !had || prev.Hash != f.Hash || (reparseAll && For(f.Path) != nil) {
			work = append(work, f)
		}
	}
	var done []parsed
	for start := 0; start < len(work); start += batchSize {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		batch := work[start:min(start+batchSize, len(work))]
		type item struct {
			f    File
			syms []Symbol
			imp  []string
			ok   bool
		}
		items := make([]item, len(batch))
		for i, f := range batch {
			items[i].f = f
			x := For(f.Path)
			if x == nil {
				continue
			}
			src, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(f.Path))) //nolint:gosec // G304: a file Walk listed under the project root
			if err != nil {
				continue
			}
			syms, imp, err := x.Extract(f.Path, src)
			if err != nil {
				continue
			}
			items[i].syms, items[i].imp, items[i].ok = syms, imp, true
		}
		err := st.Write(ctx, func(tx *store.Tx) error {
			for _, it := range items {
				lang := ""
				if x := For(it.f.Path); x != nil {
					lang = x.Lang()
				}
				id, err := tx.UpsertNode(store.Node{Project: project, Kind: store.NodeFile, Path: it.f.Path, Lang: lang, Hash: it.f.Hash})
				if err != nil {
					return err
				}
				ids[it.f.Path] = id
				if !it.ok {
					continue
				}
				keep := map[int64]bool{}
				for _, s := range it.syms {
					sid, err := tx.UpsertNode(store.Node{Project: project, Kind: store.NodeSymbol, Path: it.f.Path, Name: s.Name, Sub: s.Kind, Lang: lang, Line: s.Line})
					if err != nil {
						return err
					}
					keep[sid] = true
					if err := tx.AddEdge(id, sid, store.EdgeContains); err != nil {
						return err
					}
				}
				if _, err := tx.DeleteSymbolsNotIn(project, it.f.Path, keep); err != nil {
					return err
				}
				if err := tx.ClearEdgesFrom(project, it.f.Path, store.EdgeImports); err != nil {
					return err
				}
				done = append(done, parsed{path: it.f.Path, lang: lang, imports: it.imp})
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
	}
	stats.Reparsed = len(done)

	paths := make([]string, 0, len(live))
	for p := range live {
		paths = append(paths, p)
	}
	r := newResolver(project, paths)
	for start := 0; start < len(done); start += batchSize {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		batch := done[start:min(start+batchSize, len(done))]
		err := st.Write(ctx, func(tx *store.Tx) error {
			for _, p := range batch {
				for _, spec := range p.imports {
					for _, target := range r.resolve(p.path, spec, p.lang) {
						if err := tx.AddEdge(ids[p.path], ids[target], store.EdgeImports); err != nil {
							return err
						}
					}
				}
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
	}

	if err := linkLessons(ctx, st, project); err != nil {
		return stats, err
	}
	c, err := st.GraphCounts(project)
	if err != nil {
		return stats, err
	}
	stats.Files, stats.Symbols, stats.Edges = c.Files, c.Symbols, c.Edges
	return stats, nil
}

// resolver maps an import to the project files it names.
type resolver struct {
	module   string
	files    map[string]bool
	goDirs   map[string][]string     // directory -> its non-test .go files
	configs  map[string]*tsConfig    // directory -> its tsconfig.json or jsconfig.json settings
	packages map[string]workspacePkg // package name -> the package.json in this project that declares it
}

func newResolver(root string, paths []string) *resolver {
	r := &resolver{module: goModule(root), files: make(map[string]bool, len(paths)), goDirs: map[string][]string{}}
	for _, p := range paths {
		r.files[p] = true
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			r.goDirs[dirOf(p)] = append(r.goDirs[dirOf(p)], p)
		}
	}
	r.configs = loadConfigs(root, r.files)
	r.packages = loadPackages(root, r.files)
	return r
}

// goModule returns the module path of root's go.mod, or "" without one.
// shortcut: only the root module; a nested go.mod's imports stay unresolved, add a per-directory lookup if needed.
func goModule(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "go.mod")) //nolint:gosec // G304: go.mod of the project root
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

var tsExts = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts", ".json"}

// resolve returns the project files an import of `from` names. A relative import is resolved
// on disk; others go through the nearest tsconfig's paths and baseUrl, and an npm package
// resolves to nothing.
func (r *resolver) resolve(from, spec, lang string) []string {
	if lang == "go" {
		if r.module == "" || (spec != r.module && !strings.HasPrefix(spec, r.module+"/")) {
			return nil
		}
		return r.goDirs[strings.TrimPrefix(strings.TrimPrefix(spec, r.module), "/")]
	}
	if spec != "." && spec != ".." && !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		if cfg := r.configFor(from); cfg != nil {
			if got := r.viaConfig(cfg, spec); got != nil {
				return got
			}
		}
		return r.viaWorkspace(spec)
	}
	if f, ok := r.file(path.Join(path.Dir(from), spec)); ok {
		return []string{f}
	}
	return nil
}

// file returns the project file base names: the file itself, base plus an extension, or base/index.
func (r *resolver) file(base string) (string, bool) {
	if r.files[base] {
		return base, true
	}
	// TypeScript names the compiled file: "./a.js" is a.ts.
	stem := base
	for _, e := range []string{".js", ".jsx", ".mjs", ".cjs"} {
		if s, ok := strings.CutSuffix(base, e); ok {
			stem = s
			break
		}
	}
	for _, e := range tsExts {
		if r.files[stem+e] {
			return stem + e, true
		}
	}
	for _, e := range tsExts {
		if r.files[base+"/index"+e] {
			return base + "/index" + e, true
		}
	}
	return "", false
}
