package graph

import (
	"reflect"
	"testing"
)

func TestGoExtract(t *testing.T) {
	src := `package a

import (
	"fmt"
	x "example.com/mod/b"
	_ "embed"
)

type T struct{}

const C = 1

var V = 2

func Foo() { fmt.Println(x.Y) }

func (t *T) Bar() {}

func helper() {}
`
	syms, imports, err := For("a.go").Extract("a.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []Symbol{{"T", "type", 9}, {"C", "const", 11}, {"V", "var", 13}, {"Foo", "func", 15}, {"T.Bar", "method", 17}, {"helper", "func", 19}}
	if !reflect.DeepEqual(syms, want) {
		t.Fatalf("symbols = %+v\nwant      %+v", syms, want)
	}
	if want := []string{"fmt", "example.com/mod/b", "embed"}; !reflect.DeepEqual(imports, want) {
		t.Fatalf("imports = %v, want %v", imports, want)
	}
}

func TestGoExtractToleratesSyntaxError(t *testing.T) {
	syms, _, err := For("a.go").Extract("a.go", []byte("package a\n\nfunc A() {}\n\nfunc (\n"))
	if err != nil || len(syms) != 1 || syms[0].Name != "A" {
		t.Fatalf("symbols = %+v err = %v, want A and no error", syms, err)
	}
}

func TestTSExtract(t *testing.T) {
	src := `import x from "./a";
import {
  one,
  two,
} from "../b";
import "./side";
export * from "./c";
const m = require("./d");

export function A() {}
export default class C {}
export const b = 1;
export interface I {}
export type T = string;
export async function load() {}
function helper() {}
const hidden = 1;

async function later() {
  return import("./e");
}
`
	syms, imports, err := For("src/a.tsx").Extract("src/a.tsx", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []Symbol{{"A", "func", 10}, {"C", "class", 11}, {"b", "const", 12}, {"I", "type", 13}, {"T", "type", 14}, {"load", "func", 15}, {"helper", "func", 16}, {"later", "func", 19}}
	if !reflect.DeepEqual(syms, want) {
		t.Fatalf("symbols = %+v\nwant      %+v", syms, want)
	}
	if want := []string{"./a", "../b", "./side", "./c", "./d", "./e"}; !reflect.DeepEqual(imports, want) {
		t.Fatalf("imports = %v, want %v", imports, want)
	}
}

func TestTSExtractDedupesImports(t *testing.T) {
	_, imports, _ := For("a.ts").Extract("a.ts", []byte("import a from \"./x\";\nimport b from \"./x\";\n"))
	if !reflect.DeepEqual(imports, []string{"./x"}) {
		t.Fatalf("imports = %v", imports)
	}
}

func TestForPicksByExtension(t *testing.T) {
	for path, lang := range map[string]string{"a.go": "go", "a.ts": "ts", "a.tsx": "ts", "a.js": "ts", "a.mjs": "ts", "a.jsx": "ts"} {
		if x := For(path); x == nil || x.Lang() != lang {
			t.Errorf("For(%q) = %v, want lang %q", path, x, lang)
		}
	}
	for _, path := range []string{"README.md", "a.py", "Makefile", "a"} {
		if For(path) != nil {
			t.Errorf("For(%q) is not nil", path)
		}
	}
}
