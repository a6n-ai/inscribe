package graph

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// shortcut: a package is any package.json in the project with a name, found or not in a workspace
// manifest. Only packages inside this project resolve: a dependency installed from another
// repository (realm's @foundry/*) is outside this graph. Conditions are tried in a fixed order,
// not by the bundler's real rules.

type rawPackage struct {
	Name    string          `json:"name"`
	Main    string          `json:"main"`
	Module  string          `json:"module"`
	Types   string          `json:"types"`
	Typings string          `json:"typings"`
	Exports json.RawMessage `json:"exports"`
}

type workspacePkg struct {
	dir string
	raw rawPackage
}

// conditionOrder is the order export conditions are tried in. Source-like conditions come first
// because the graph reads source files, not build output.
var conditionOrder = []string{"source", "import", "module", "default", "require", "node", "types", "style"}

// distDirs are output directories whose files usually exist as sources under src/.
var distDirs = map[string]bool{"dist": true, "build": true, "lib": true, "out": true, "esm": true, "cjs": true}

// loadPackages maps package names to the package.json that declares them. A name declared twice
// is dropped: guessing the wrong package is worse than leaving the import unresolved.
func loadPackages(root string, files map[string]bool) map[string]workspacePkg {
	out := map[string]workspacePkg{}
	dup := map[string]bool{}
	var names []string
	for p := range files {
		if path.Base(p) == "package.json" {
			names = append(names, p)
		}
	}
	sort.Strings(names)
	for _, p := range names {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p))) //nolint:gosec // G304: a package.json Walk listed under the project root
		if err != nil {
			continue
		}
		var raw rawPackage
		if json.Unmarshal(b, &raw) != nil || raw.Name == "" {
			continue
		}
		if _, seen := out[raw.Name]; seen {
			dup[raw.Name] = true
			continue
		}
		out[raw.Name] = workspacePkg{dir: dirOf(p), raw: raw}
	}
	for n := range dup {
		delete(out, n)
	}
	return out
}

// splitPackage splits "@scope/name/sub/path" into the package name and the subpath ("." for none).
func splitPackage(spec string) (name, sub string) {
	parts := strings.Split(spec, "/")
	n := 1
	if strings.HasPrefix(spec, "@") {
		n = 2
	}
	if len(parts) < n {
		return spec, "."
	}
	name = strings.Join(parts[:n], "/")
	if len(parts) == n {
		return name, "."
	}
	return name, "./" + strings.Join(parts[n:], "/")
}

// viaWorkspace resolves an import of a package that lives in this project.
func (r *resolver) viaWorkspace(spec string) []string {
	name, sub := splitPackage(spec)
	pkg, ok := r.packages[name]
	if !ok {
		return nil
	}
	var cands []string
	if len(pkg.raw.Exports) > 0 {
		cands = exportTargets(pkg.raw.Exports, sub)
	}
	if sub == "." {
		cands = append(cands, pkg.raw.Module, pkg.raw.Main, pkg.raw.Types, pkg.raw.Typings, "./src/index", "./index")
	} else {
		cands = append(cands, sub, "./src/"+strings.TrimPrefix(sub, "./"))
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if f, ok := r.packageFile(pkg.dir, c); ok {
			return []string{f}
		}
	}
	return nil
}

// packageFile resolves a path written in a package.json to a project file: as given, without a
// declaration suffix, or under src/ when it points into a build directory that is not committed.
func (r *resolver) packageFile(dir, p string) (string, bool) {
	p = strings.TrimPrefix(p, "./")
	for _, suffix := range []string{"", ".d.ts", ".d.mts", ".d.cts"} {
		stem := strings.TrimSuffix(p, suffix)
		if suffix != "" && stem == p {
			continue
		}
		if f, ok := r.file(path.Join(dir, stem)); ok {
			return f, true
		}
		if first, rest, cut := strings.Cut(stem, "/"); cut && distDirs[first] {
			if f, ok := r.file(path.Join(dir, "src", rest)); ok {
				return f, true
			}
		}
	}
	return "", false
}

// exportTargets returns the candidate files the "exports" field gives for a subpath, best first.
func exportTargets(raw json.RawMessage, sub string) []string {
	var asMap map[string]json.RawMessage
	if json.Unmarshal(raw, &asMap) != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil && sub == "." {
			return []string{s}
		}
		return nil
	}
	subpaths := false
	for k := range asMap {
		if strings.HasPrefix(k, ".") {
			subpaths = true
			break
		}
	}
	if !subpaths { // a conditions object: it describes the package root
		if sub != "." {
			return nil
		}
		return conditionTargets(raw, 0)
	}
	if v, ok := asMap[sub]; ok {
		return conditionTargets(v, 0)
	}
	best, bestLen := "", -1
	for k := range asMap {
		star := strings.Index(k, "*")
		if star < 0 || !strings.HasPrefix(sub, k[:star]) || !strings.HasSuffix(sub, k[star+1:]) || len(sub) < len(k)-1 {
			continue
		}
		if star > bestLen {
			best, bestLen = k, star
		}
	}
	if bestLen < 0 {
		return nil
	}
	star := strings.Index(best, "*")
	captured := sub[star : len(sub)-len(best[star+1:])]
	var out []string
	for _, t := range conditionTargets(asMap[best], 0) {
		out = append(out, strings.Replace(t, "*", captured, 1))
	}
	return out
}

// conditionTargets flattens an export value (a path, a list, or a conditions object) into
// candidate paths in conditionOrder.
func conditionTargets(raw json.RawMessage, depth int) []string {
	if depth > 5 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, v := range list {
			out = append(out, conditionTargets(v, depth+1)...)
		}
		return out
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, k := range conditionOrder {
		if v, ok := m[k]; ok {
			seen[k] = true
			out = append(out, conditionTargets(v, depth+1)...)
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		out = append(out, conditionTargets(m[k], depth+1)...)
	}
	return out
}
