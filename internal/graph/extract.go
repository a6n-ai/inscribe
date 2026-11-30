package graph

import (
	"path/filepath"
	"strings"
)

// Symbol is a top-level declaration of a file.
type Symbol struct {
	Name string
	Kind string // func, method, type, class, const, var
	Line int
}

// Extractor reads one language: a file's top-level symbols and the import paths it names.
type Extractor interface {
	Lang() string
	Extract(path string, src []byte) (syms []Symbol, imports []string, err error)
}

// For returns the extractor for a file path, or nil when the graph does not read that language.
func For(path string) Extractor {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return goExtractor{}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts":
		return tsExtractor{}
	}
	return nil
}

// dedupe drops repeats, keeping the first occurrence's order.
func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
