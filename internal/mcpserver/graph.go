package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/a6n-ai/inscribe"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type graphIn struct {
	Path    string `json:"path,omitempty" jsonschema:"a file in the project, relative to it or absolute"`
	Symbol  string `json:"symbol,omitempty" jsonschema:"a top-level function, type, class or constant name; used when path is empty"`
	Project string `json:"project,omitempty" jsonschema:"optional; a directory inside this session's folder, resolved to its git root. Omit to use the session project"`
}

const maxMemoryLine = 160

func graphTool(h *inscribe.Inscribe, project string) mcp.ToolHandlerFor[graphIn, any] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in graphIn) (*mcp.CallToolResult, any, error) {
		if in.Path == "" && in.Symbol == "" {
			return nil, nil, errors.New("give a path or a symbol")
		}
		proj, err := scopedProject(in.Project, project)
		if err != nil {
			return nil, nil, err
		}
		built, err := h.GraphBuilt(proj)
		if err != nil {
			return nil, nil, err
		}
		if !built {
			return textResult(fmt.Sprintf("the code graph of %s is not built; run `inscribe graph build` in it", proj)), nil, nil
		}
		path := in.Path
		if path == "" {
			defs, err := h.GraphDefinitions(proj, in.Symbol)
			if err != nil {
				return nil, nil, err
			}
			switch len(defs) {
			case 0:
				return nil, nil, fmt.Errorf("no symbol %q in the graph (top-level declarations only)", in.Symbol)
			case 1:
				path = defs[0].Path
			default:
				var b strings.Builder
				fmt.Fprintf(&b, "%q is declared in %d files; pass path to pick one:\n", in.Symbol, len(defs))
				for _, d := range defs {
					fmt.Fprintf(&b, "  %s:%d (%s)\n", d.Path, d.Line, d.Kind)
				}
				return textResult(b.String()), nil, nil
			}
		} else {
			rel, err := lessonFiles([]string{path}, proj)
			if err != nil {
				return nil, nil, err
			}
			path = rel[0]
		}
		v, err := h.GraphFile(proj, path)
		if err != nil {
			return nil, nil, err
		}
		if v == nil {
			return nil, nil, fmt.Errorf("%s is not in the graph (new or ignored file? run `inscribe graph build`)", path)
		}
		return textResult(renderGraph(v)), nil, nil
	}
}

func renderGraph(v *inscribe.GraphView) string {
	var b strings.Builder
	lang := v.Lang
	if lang == "" {
		lang = "no extractor"
	}
	fmt.Fprintf(&b, "%s (%s)\n", v.Path, lang)
	list := func(label string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", label, strings.Join(items, ", "))
		}
	}
	list("imports", v.Imports)
	list("imported by", v.ImportedBy)
	var syms []string
	for _, s := range v.Symbols {
		syms = append(syms, fmt.Sprintf("%s (%s:%d)", s.Name, s.Kind, s.Line))
	}
	list("symbols", syms)
	for _, m := range v.Memories {
		text := m.Text
		if utf8.RuneCountInString(text) > maxMemoryLine {
			text = string([]rune(text)[:maxMemoryLine]) + "..."
		}
		fmt.Fprintf(&b, "memory %s [%s] %s\n", m.ID, m.Type, text)
	}
	return b.String()
}
