// Command inscribe is the Inscribe CLI: agent hooks and memory management.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/a6n-ai/inscribe/internal/capture"

	_ "github.com/a6n-ai/inscribe/agent/claudecode"
	_ "github.com/a6n-ai/inscribe/agent/codex"
	_ "github.com/a6n-ai/inscribe/agent/gemini"
)

const usage = `usage: inscribe <command> [args]
commands: setup, hook, install, uninstall, recall, remember, forget, why, list, doctor, import, retention, consolidate, score, graph, stats, serve, undo, sync, mcp, update, version`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "hook":
		return hookCmd(args[1:], stdin, stdout)
	case "setup":
		code, serr := setupCmd(args[1:], stdin, stdout)
		if serr != nil {
			fmt.Fprintln(stderr, "inscribe:", serr)
		}
		return code
	case "stats":
		return statsCmd(args[1:], stdout, stderr)
	case "install":
		err = installCmd(args[1:], stdout)
	case "uninstall":
		err = uninstallCmd(args[1:], stdout)
	case "update":
		err = updateCmd(stdout, stderr)
	case "recall":
		err = recallCmd(args[1:], stdout)
	case "remember":
		err = rememberCmd(args[1:], stdout)
	case "forget":
		err = forgetCmd(args[1:], stdout)
	case "why":
		err = whyCmd(args[1:], stdout)
	case "list":
		err = listCmd(args[1:], stdout)
	case "import":
		err = importCmd(args[1:], stdout)
	case "retention":
		err = retentionCmd(args[1:], stdin, stdout)
	case "consolidate":
		err = consolidateCmd(args[1:], stdout)
	case "score":
		err = scoreCmd(args[1:], stdout)
	case "graph":
		err = graphCmd(args[1:], stdout)
	case "serve":
		err = serveCmd(args[1:], stdout)
	case "undo":
		err = undoCmd(args[1:], stdout)
	case "sync":
		err = syncCmd(args[1:], stdout)
	case "mcp":
		err = mcpCmd(args[1:])
	case "version":
		err = versionCmd(stdout)
	case "doctor":
		err = doctorCmd(stdout)
	default:
		err = fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
	if err != nil {
		fmt.Fprintln(stderr, "inscribe:", err)
		return 1
	}
	return 0
}

func defaultProject() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return capture.ResolveProject(cwd)
}

// parseInterspersed parses flags that may come before or after positional
// arguments, which the standard flag package does not do on its own.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}
