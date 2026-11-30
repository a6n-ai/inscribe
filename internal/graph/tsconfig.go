package graph

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// shortcut: only tsconfig.json and jsconfig.json found in the project are read, and only paths,
// baseUrl and relative extends. Workspace package names (@scope/pkg) and extends of an npm
// package are not resolved; read each package.json "name" if cross-package edges matter.

// configFile matches the names that can change how imports resolve: tsconfig.json,
// tsconfig.base.json, jsconfig.json and the like, and package.json (names, entry points, exports).
var configFile = regexp.MustCompile(`^(?:(?:ts|js)config(?:\.[\w-]+)?\.json|package\.json)$`)

func isConfigFile(p string) bool { return configFile.MatchString(path.Base(p)) }

const maxExtendsDepth = 8

type aliasRule struct {
	prefix, suffix string
	star           bool
	targets        []string
}

// tsConfig is what one tsconfig.json says about resolving imports of the files under its directory.
type tsConfig struct {
	pathsDir string // directory the paths targets resolve against when no baseUrl is set
	urlDir   string // baseUrl, as a project-relative directory
	hasURL   bool
	rules    []aliasRule
}

func (c *tsConfig) targetDir() string {
	if c.hasURL {
		return c.urlDir
	}
	return c.pathsDir
}

type rawTSConfig struct {
	Extends         json.RawMessage `json:"extends"`
	CompilerOptions struct {
		BaseURL *string             `json:"baseUrl"`
		Paths   map[string][]string `json:"paths"`
	} `json:"compilerOptions"`
}

func parseTSConfig(b []byte) (rawTSConfig, error) {
	var c rawTSConfig
	err := json.Unmarshal(stripJSONC(b), &c)
	return c, err
}

// stripJSONC removes // and /* */ comments, then trailing commas, leaving strings untouched.
func stripJSONC(b []byte) []byte {
	return dropTrailingCommas(dropComments(b))
}

// copyString appends the string literal that starts at b[i] (a quote) to out and returns
// the index of its closing quote.
func copyString(out, b []byte, i int) ([]byte, int) {
	out = append(out, b[i])
	for i++; i < len(b); i++ {
		out = append(out, b[i])
		if b[i] == '\\' && i+1 < len(b) {
			i++
			out = append(out, b[i])
		} else if b[i] == '"' {
			break
		}
	}
	return out, i
}

func dropComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '"':
			out, i = copyString(out, b, i)
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			for i += 2; i+1 < len(b) && (b[i] != '*' || b[i+1] != '/'); i++ {
			}
			i++
			out = append(out, ' ')
		default:
			out = append(out, b[i])
		}
	}
	return out
}

func dropTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"':
			out, i = copyString(out, b, i)
		case ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
			out = append(out, ',')
		default:
			out = append(out, b[i])
		}
	}
	return out
}

func dirOf(p string) string {
	d := path.Dir(p)
	if d == "." {
		return ""
	}
	return d
}

// effective is a config with everything its extends chain adds.
type effective struct {
	urlDir   string
	hasURL   bool
	paths    map[string][]string
	pathsDir string
	hasPaths bool
}

// tsLoader reads and merges configs of one project.
type tsLoader struct {
	root  string
	files map[string]bool
	raw   map[string]*rawTSConfig
}

func (l *tsLoader) read(rel string) *rawTSConfig {
	if c, ok := l.raw[rel]; ok {
		return c
	}
	var out *rawTSConfig
	if b, err := os.ReadFile(filepath.Join(l.root, filepath.FromSlash(rel))); err == nil {
		if c, err := parseTSConfig(b); err == nil {
			out = &c
		}
	}
	l.raw[rel] = out
	return out
}

// extends returns the project files a config extends, in order. A package name is not followed.
func extendsOf(rel string, raw json.RawMessage) []string {
	var one string
	var many []string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		many = []string{one}
	} else {
		_ = json.Unmarshal(raw, &many)
	}
	var out []string
	for _, e := range many {
		if !strings.HasPrefix(e, ".") {
			continue
		}
		t := path.Join(dirOf(rel), e)
		if !strings.HasSuffix(t, ".json") {
			t += ".json"
		}
		out = append(out, t)
	}
	return out
}

func (l *tsLoader) effective(rel string, depth int, seen map[string]bool) effective {
	var eff effective
	c := l.read(rel)
	if c == nil || depth > maxExtendsDepth || seen[rel] {
		return eff
	}
	seen[rel] = true
	defer delete(seen, rel)
	for _, parent := range extendsOf(rel, c.Extends) {
		if !l.files[parent] {
			continue
		}
		p := l.effective(parent, depth+1, seen)
		if p.hasURL {
			eff.urlDir, eff.hasURL = p.urlDir, true
		}
		if p.hasPaths {
			eff.paths, eff.pathsDir, eff.hasPaths = p.paths, p.pathsDir, true
		}
	}
	if c.CompilerOptions.BaseURL != nil {
		eff.urlDir, eff.hasURL = path.Join(dirOf(rel), *c.CompilerOptions.BaseURL), true
	}
	if c.CompilerOptions.Paths != nil {
		eff.paths, eff.pathsDir, eff.hasPaths = c.CompilerOptions.Paths, dirOf(rel), true
	}
	return eff
}

// loadConfigs returns the usable config of every directory that has a tsconfig.json or jsconfig.json.
// A directory with both uses tsconfig.json.
func loadConfigs(root string, files map[string]bool) map[string]*tsConfig {
	l := &tsLoader{root: root, files: files, raw: map[string]*rawTSConfig{}}
	out := map[string]*tsConfig{}
	for _, name := range []string{"jsconfig.json", "tsconfig.json"} {
		for p := range files {
			if path.Base(p) != name {
				continue
			}
			eff := l.effective(p, 0, map[string]bool{})
			if !eff.hasURL && !eff.hasPaths {
				continue
			}
			c := &tsConfig{pathsDir: eff.pathsDir, urlDir: eff.urlDir, hasURL: eff.hasURL}
			for key, targets := range eff.paths {
				r := aliasRule{targets: targets}
				if i := strings.Index(key, "*"); i >= 0 {
					r.prefix, r.suffix, r.star = key[:i], key[i+1:], true
				} else {
					r.prefix = key
				}
				c.rules = append(c.rules, r)
			}
			// Exact keys first, then the longest prefix: the pattern TypeScript tries first.
			sort.Slice(c.rules, func(i, j int) bool {
				a, b := c.rules[i], c.rules[j]
				if a.star != b.star {
					return !a.star
				}
				if len(a.prefix) != len(b.prefix) {
					return len(a.prefix) > len(b.prefix)
				}
				return a.prefix+a.suffix < b.prefix+b.suffix
			})
			out[dirOf(p)] = c
		}
	}
	return out
}

func (r aliasRule) match(spec string) (captured string, ok bool) {
	if !r.star {
		return "", spec == r.prefix
	}
	if len(spec) < len(r.prefix)+len(r.suffix) || !strings.HasPrefix(spec, r.prefix) || !strings.HasSuffix(spec, r.suffix) {
		return "", false
	}
	return spec[len(r.prefix) : len(spec)-len(r.suffix)], true
}

// configFor returns the config governing a file: the nearest one above it.
func (r *resolver) configFor(from string) *tsConfig {
	for d := dirOf(from); ; d = dirOf(d) {
		if c, ok := r.configs[d]; ok {
			return c
		}
		if d == "" {
			return nil
		}
	}
}

// viaConfig resolves a non-relative import with the paths and baseUrl of cfg.
func (r *resolver) viaConfig(cfg *tsConfig, spec string) []string {
	for _, rule := range cfg.rules {
		captured, ok := rule.match(spec)
		if !ok {
			continue
		}
		for _, t := range rule.targets {
			if rule.star {
				t = strings.Replace(t, "*", captured, 1)
			}
			if f, ok := r.file(path.Join(cfg.targetDir(), t)); ok {
				return []string{f}
			}
		}
		break // the best matching pattern decides; TypeScript does not try the next one
	}
	if cfg.hasURL {
		if f, ok := r.file(path.Join(cfg.urlDir, spec)); ok {
			return []string{f}
		}
	}
	return nil
}
