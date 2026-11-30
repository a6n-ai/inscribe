package graph

import "testing"

func TestWorkspacePackageResolvesByNameAndSubpath(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"packages/a/package.json":   `{ "name": "@x/a", "exports": { ".": "./src/index.ts", "./util": "./src/util.ts", "./tokens.css": { "style": "./src/tokens.css", "default": "./src/tokens.css" } } }`,
		"packages/a/src/index.ts":   "export default 1;\n",
		"packages/a/src/util.ts":    "export default 2;\n",
		"packages/a/src/tokens.css": ":root {}\n",
		"apps/web/page.ts":          "import a from \"@x/a\";\nimport u from \"@x/a/util\";\nimport c from \"@x/a/tokens.css\";\n",
	})
	e.build()
	want := []string{"packages/a/src/index.ts", "packages/a/src/tokens.css", "packages/a/src/util.ts"}
	if got := e.imports("apps/web/page.ts"); !eq(got, want) {
		t.Fatalf("imports %v, want %v", got, want)
	}
}

func TestWorkspaceBuiltEntryFallsBackToSource(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"libs/core/package.json":  `{ "name": "core", "main": "./dist/index.js", "types": "./dist/index.d.ts" }`,
		"libs/core/src/index.ts":  "export default 1;\n",
		"libs/core/src/deep/x.ts": "export default 2;\n",
		"app/a.ts":                "import c from \"core\";\nimport x from \"core/deep/x\";\n",
	})
	e.build()
	if got := e.imports("app/a.ts"); !eq(got, []string{"libs/core/src/deep/x.ts", "libs/core/src/index.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestWorkspaceConditionsAndPatterns(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"packages/b/package.json":      `{ "name": "@x/b", "exports": { ".": { "types": "./dist/index.d.ts", "import": "./src/index.ts", "require": "./dist/index.cjs" }, "./ui/*": "./src/ui/*.tsx" } }`,
		"packages/b/src/index.ts":      "export default 1;\n",
		"packages/b/src/ui/button.tsx": "export default 2;\n",
		"app/a.ts":                     "import b from \"@x/b\";\nimport btn from \"@x/b/ui/button\";\n",
	})
	e.build()
	if got := e.imports("app/a.ts"); !eq(got, []string{"packages/b/src/index.ts", "packages/b/src/ui/button.tsx"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestWorkspaceSubpathWithoutExportsAndNoEntryFields(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"pkgs/c/package.json": `{ "name": "c" }`,
		"pkgs/c/src/index.ts": "export default 1;\n",
		"pkgs/c/lib/x.ts":     "export default 2;\n",
		"app/a.ts":            "import c from \"c\";\nimport x from \"c/lib/x\";\n",
	})
	e.build()
	if got := e.imports("app/a.ts"); !eq(got, []string{"pkgs/c/lib/x.ts", "pkgs/c/src/index.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestWorkspaceIgnoresUnknownExternalAndAmbiguousNames(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"one/package.json": `{ "name": "dup" }`,
		"one/index.ts":     "export default 1;\n",
		"two/package.json": `{ "name": "dup" }`,
		"two/index.ts":     "export default 2;\n",
		"app/a.ts":         "import r from \"react\";\nimport n from \"@x/nope\";\nimport d from \"dup\";\n",
		"bad/package.json": `{ nope`,
	})
	e.build()
	if got := e.imports("app/a.ts"); len(got) != 0 {
		t.Fatalf("imports %v, want none", got)
	}
}

func TestTSConfigPathsBeatWorkspacePackages(t *testing.T) {
	_, e := aliasRepo(t, map[string]string{
		"tsconfig.json":           `{ "compilerOptions": { "paths": { "@x/a": ["./override.ts"] } } }`,
		"override.ts":             "export default 0;\n",
		"packages/a/package.json": `{ "name": "@x/a", "main": "./src/index.ts" }`,
		"packages/a/src/index.ts": "export default 1;\n",
		"app.ts":                  "import a from \"@x/a\";\n",
	})
	e.build()
	if got := e.imports("app.ts"); !eq(got, []string{"override.ts"}) {
		t.Fatalf("imports %v", got)
	}
}

func TestEditingPackageJSONReresolvesUnchangedImporters(t *testing.T) {
	root, e := aliasRepo(t, map[string]string{
		"packages/a/package.json": `{ "name": "@x/a", "main": "./src/one.ts" }`,
		"packages/a/src/one.ts":   "export default 1;\n",
		"packages/a/src/two.ts":   "export default 2;\n",
		"app.ts":                  "import a from \"@x/a\";\n",
	})
	e.build()
	if got := e.imports("app.ts"); !eq(got, []string{"packages/a/src/one.ts"}) {
		t.Fatalf("first build imports %v", got)
	}
	put(t, root, "packages/a/package.json", `{ "name": "@x/a", "main": "./src/two.ts" }`)
	e.build()
	if got := e.imports("app.ts"); !eq(got, []string{"packages/a/src/two.ts"}) {
		t.Fatalf("imports after the package.json edit: %v", got)
	}
}
