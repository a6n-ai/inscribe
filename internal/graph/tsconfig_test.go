package graph

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/a6n-ai/inscribe/internal/store"
)

func TestStripJSONC(t *testing.T) {
	in := `{
  // a line comment
  "a": "http://x.test/*not a comment*/", /* block
  comment */
  "b": ["x", "y",],
  "c": "quote \" // still a string",
}`
	clean := string(stripJSONC([]byte(in)))
	for _, bad := range []string{"a line comment", "block\n  comment", ",]", ",\n}"} {
		if strings.Contains(clean, bad) {
			t.Errorf("comment or trailing comma %q survived:\n%s", bad, clean)
		}
	}
	for _, keep := range []string{`"http://x.test/*not a comment*/"`, `"quote \" // still a string"`} {
		if !strings.Contains(clean, keep) {
			t.Errorf("string %q was damaged:\n%s", keep, clean)
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(clean), &out); err != nil {
		t.Fatalf("cleaned text is not JSON: %v\n%s", err, clean)
	}
}

func aliasRepo(t *testing.T, files map[string]string) (string, *buildEnv) {
	t.Helper()
	root := gitRepo(t)
	for p, body := range files {
		put(t, root, p, body)
	}
	return root, &buildEnv{t: t, st: openStore(t), root: root}
}

type buildEnv struct {
	t    *testing.T
	st   *store.Store
	root string
}

func (e *buildEnv) build() Stats { return build(e.t, e.st, e.root) }

func (e *buildEnv) imports(path string) []string { return importsOf(e.t, e.st, e.root, path) }

func TestAliasPathsResolveWithinTheirApp(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"apps/web/tsconfig.json": `{ "compilerOptions": { "baseUrl": ".", "paths": { "@/*": ["./*"] } } }`,
		"apps/web/app/page.tsx":  "import x from \"@/lib/x\";\n",
		"apps/web/lib/x.ts":      "export default 1;\n",
		"apps/api/src/main.ts":   "import x from \"@/lib/x\";\n",
		"apps/api/lib/x.ts":      "export default 2;\n",
	})
	e.build()
	if got := e.imports("apps/web/app/page.tsx"); !eq(got, []string{"apps/web/lib/x.ts"}) {
		t.Fatalf("web imports %v", got)
	}
	if got := e.imports("apps/api/src/main.ts"); len(got) != 0 {
		t.Fatalf("an app with no tsconfig resolved an alias: %v", got)
	}
}

func TestAliasWithoutBaseURLUsesTheConfigDirectory(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"pkg/tsconfig.json": `{ "compilerOptions": { "paths": { "~/*": ["src/*"] } } }`,
		"pkg/src/a.ts":      "import b from \"~/b\";\n",
		"pkg/src/b.ts":      "export default 1;\n",
	})
	e.build()
	if got := e.imports("pkg/src/a.ts"); !eq(got, []string{"pkg/src/b.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestAliasLongestPrefixWins(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json":            `{ "compilerOptions": { "baseUrl": ".", "paths": { "@/*": ["./*"], "@/ui/*": ["./components/ui/*"] } } }`,
		"app.ts":                   "import b from \"@/ui/button\";\n",
		"ui/button.ts":             "export default 1;\n",
		"components/ui/button.tsx": "export default 2;\n",
	})
	e.build()
	if got := e.imports("app.ts"); !eq(got, []string{"components/ui/button.tsx"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestAliasExactKeyAndFallbackTarget(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json":       `{ "compilerOptions": { "baseUrl": ".", "paths": { "lib": ["./vendor/lib/index.ts"], "x/*": ["./missing/*", "./real/*"] } } }`,
		"a.ts":                "import l from \"lib\";\nimport y from \"x/y\";\n",
		"vendor/lib/index.ts": "export default 1;\n",
		"real/y.ts":           "export default 2;\n",
	})
	e.build()
	if got := e.imports("a.ts"); !eq(got, []string{"real/y.ts", "vendor/lib/index.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestExtendsInheritsBaseURLAndPaths(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.base.json":       `{ "compilerOptions": { "baseUrl": ".", "paths": { "@/*": ["./src/*"] } } }`,
		"apps/web/tsconfig.json":   `{ "extends": "../../tsconfig.base.json" }`,
		"apps/web/x.ts":            "import a from \"@/a\";\n",
		"src/a.ts":                 "export default 1;\n",
		"apps/web/src/a.ts":        "export default 2;\n",
		"apps/other/tsconfig.json": `{ "extends": ["../../tsconfig.base.json"], "compilerOptions": { "paths": { "@/*": ["./lib/*"] } } }`,
		"apps/other/y.ts":          "import a from \"@/a\";\n",
		"apps/other/lib/a.ts":      "export default 3;\n",
		"apps/other/src/a.ts":      "export default 4;\n",
		"lib/a.ts":                 "export default 5;\n",
	})
	e.build()
	// Inherited paths resolve against the inherited baseUrl, which is the base config's directory.
	if got := e.imports("apps/web/x.ts"); !eq(got, []string{"src/a.ts"}) {
		t.Fatalf("web imports %v", got)
	}
	// A child's own paths replace the parent's; baseUrl still comes from the parent (the repo root).
	if got := e.imports("apps/other/y.ts"); !eq(got, []string{"lib/a.ts"}) {
		t.Fatalf("other imports %v", got)
	}
}

func TestBaseURLResolvesBareImports(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json":  `{ "compilerOptions": { "baseUrl": "src" } }`,
		"src/a.ts":       "import u from \"utils/x\";\nimport r from \"react\";\n",
		"src/utils/x.ts": "export default 1;\n",
	})
	e.build()
	if got := e.imports("src/a.ts"); !eq(got, []string{"src/utils/x.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestConfigWithCommentsAndTrailingCommas(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json": "{\n  // Next.js\n  \"compilerOptions\": {\n    \"paths\": { \"@/*\": [\"./*\",], }, /* x */\n  },\n}\n",
		"a.ts":          "import b from \"@/b\";\n",
		"b.ts":          "export default 1;\n",
	})
	e.build()
	if got := e.imports("a.ts"); !eq(got, []string{"b.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestBrokenOrCyclicConfigsAreHarmless(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"broken/tsconfig.json": `{ not json`,
		"broken/a.ts":          "import b from \"./b\";\nimport c from \"@/c\";\n",
		"broken/b.ts":          "export default 1;\n",
		"loop/tsconfig.json":   `{ "extends": "./other.json" }`,
		"loop/other.json":      `{ "extends": "./tsconfig.json" }`,
		"loop/a.ts":            "import b from \"@/b\";\n",
	})
	e.build()
	if got := e.imports("broken/a.ts"); !eq(got, []string{"broken/b.ts"}) {
		t.Fatalf("relative imports must still resolve: %v", got)
	}
	if got := e.imports("loop/a.ts"); len(got) != 0 {
		t.Fatalf("imports %v", got)
	}
}

func TestAliasTargetOutsideTheProjectIsIgnored(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json": `{ "compilerOptions": { "paths": { "@/*": ["../../*"] } } }`,
		"a.ts":          "import b from \"@/etc/passwd\";\n",
	})
	e.build()
	if got := e.imports("a.ts"); len(got) != 0 {
		t.Fatalf("imports %v", got)
	}
}

func TestEditingTheConfigReresolvesUnchangedImporters(t *testing.T) {
	root, e := aliasRepo(t, map[string]string{
		"tsconfig.json": `{ "compilerOptions": { "paths": { "@/*": ["./one/*"] } } }`,
		"a.ts":          "import b from \"@/b\";\n",
		"one/b.ts":      "export default 1;\n",
		"two/b.ts":      "export default 2;\n",
	})
	e.build()
	if got := e.imports("a.ts"); !eq(got, []string{"one/b.ts"}) {
		t.Fatalf("first build imports %v", got)
	}
	put(t, root, "tsconfig.json", `{ "compilerOptions": { "paths": { "@/*": ["./two/*"] } } }`)
	e.build()
	if got := e.imports("a.ts"); !eq(got, []string{"two/b.ts"}) {
		t.Fatalf("imports after the config edit: %v", got)
	}
}
