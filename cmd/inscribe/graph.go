package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/a6n-ai/inscribe/internal/capture"
	"github.com/a6n-ai/inscribe/internal/config"
	"github.com/a6n-ai/inscribe/internal/graph"
	"github.com/a6n-ai/inscribe/internal/store"
)

const graphUsage = "usage: inscribe graph build [--project DIR] [--auto] | inscribe graph status [--project DIR]"

// graphBuildTimeout bounds one background build; the next session start picks up where it left off.
const graphBuildTimeout = 10 * time.Minute

func graphCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 || (args[0] != "build" && args[0] != "status") {
		return errors.New(graphUsage)
	}
	fs := flag.NewFlagSet("graph "+args[0], flag.ContinueOnError)
	projectFlag := fs.String("project", "", "project directory (default: the git root of the current directory)")
	auto := fs.Bool("auto", false, "started by a hook: do nothing when graph.auto is off")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	project := *projectFlag
	if project == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		project = cwd
	}
	project = capture.ResolveProject(project)
	home := config.Home()
	if args[0] == "build" && *auto {
		cfg, _, err := config.Load(home, project)
		if err != nil {
			return err
		}
		if !cfg.Graph.Auto {
			return nil
		}
	}
	if args[0] == "build" {
		return graphBuild(home, project, stdout)
	}
	return graphStatus(home, project, stdout)
}

func graphBuild(home, project string, stdout io.Writer) error {
	release, ok, err := graph.Lock(home, project)
	if err != nil {
		return err
	}
	if !ok {
		_, err = fmt.Fprintf(stdout, "graph: a build of %s is already running\n", project)
		return err
	}
	defer release()
	st, err := store.Open(filepath.Join(home, "inscribe.db"), false)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), graphBuildTimeout)
	defer cancel()
	s, err := graph.Build(ctx, st, project)
	if errors.Is(err, graph.ErrNotGit) {
		_, err = fmt.Fprintf(stdout, "graph: %s is not a git repository, nothing to build\n", project)
		return err
	}
	if err != nil {
		logLine(home, "graph build %s: %v", project, err)
		return err
	}
	_, err = fmt.Fprintf(stdout, "graph: %d files, %d symbols, %d import edges (added %d, removed %d, reparsed %d, skipped %d)\n",
		s.Files, s.Symbols, s.Edges, s.Added, s.Removed, s.Reparsed, s.Skipped)
	return err
}

func graphStatus(home, project string, stdout io.Writer) error {
	st, err := store.Open(filepath.Join(home, "inscribe.db"), false)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	c, err := st.GraphCounts(project)
	if err != nil {
		return err
	}
	if c.Files == 0 {
		_, err = fmt.Fprintf(stdout, "graph %s: not built (run: inscribe graph build)\n", project)
		return err
	}
	_, err = fmt.Fprintf(stdout, "graph %s\n  %d files, %d symbols, %d import edges\n  memories linked to files: %d (%d point at files that are gone)\n",
		project, c.Files, c.Symbols, c.Edges, c.Linked, c.Dangling)
	return err
}
