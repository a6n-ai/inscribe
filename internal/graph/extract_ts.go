package graph

import (
	"regexp"
	"strings"
)

type tsExtractor struct{}

func (tsExtractor) Lang() string { return "ts" }

// shortcut: regexps, not a parser. They read column-0 declarations only and match "from" or
// "require" inside strings and comments. Upgrade to tree-sitter if symbol recall matters.
var (
	tsImport = regexp.MustCompile(`(?m)(?:\bfrom\s+|\bimport\s*\(\s*|\brequire\s*\(\s*|^[ \t]*import\s+)['"]([^'"\n]+)['"]`)
	tsFunc   = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:async\s+)?function\*?\s+([A-Za-z_$][\w$]*)`)
	tsClass  = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`)
	tsType   = regexp.MustCompile(`^(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:const\s+)?(?:interface|type|enum)\s+([A-Za-z_$][\w$]*)`)
	tsConst  = regexp.MustCompile(`^export\s+(?:const|let|var)\s+([A-Za-z_$][\w$]*)`)
)

func (tsExtractor) Extract(_ string, src []byte) ([]Symbol, []string, error) {
	text := string(src)
	var syms []Symbol
	for i, line := range strings.Split(text, "\n") {
		for _, p := range []struct {
			re   *regexp.Regexp
			kind string
		}{{tsFunc, "func"}, {tsClass, "class"}, {tsType, "type"}, {tsConst, "const"}} {
			if m := p.re.FindStringSubmatch(line); m != nil {
				syms = append(syms, Symbol{Name: m[1], Kind: p.kind, Line: i + 1})
				break
			}
		}
	}
	var imports []string
	for _, m := range tsImport.FindAllStringSubmatch(text, -1) {
		imports = append(imports, m[1])
	}
	return syms, dedupe(imports), nil
}
