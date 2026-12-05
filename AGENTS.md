# Inscribe — agent guide

Local-first Go memory engine for coding agents. Orientation: [`README.md`](README.md).

## Commands

```sh
make build
make test
make lint
```

## Shared conventions

- Match the repo's language and patterns. Comment only the non-obvious why.
- Read a file before editing it. Search all callers before changing a function.
- Use `rg` and `fd`.
- Before commit: typecheck what changed; test changed logic only. CI runs the full suite.
- Never commit secrets or local AI config (`.cursor/`, MCP config).
- Push only these docs: `README.md`, `ARCHITECTURE.md`, `SECURITY.md`, `AGENTS.md`, `CLAUDE.md`. Write every other doc (specs, plans, design, notes) to `.agents/docs/`, which is gitignored.

## Learned User Preferences

- Keep extractors and prompt-time recall model-free. Do not add an LLM on the hook path; LLM review was deferred there.
- Normalize every agent's transcript into one shared Letta trajectory record, and keep learned memories in Inscribe's typed schema rather than storing them as trajectory turns.

## Learned Workspace Facts

- Inscribe is a local-first Go memory engine for coding agents. Hooks capture Claude Code, Codex, and Gemini CLI; plain Go extractors upsert typed memories in SQLite; recall injects a few short lines at session start, on prompts, and when a known error returns. Capture and recall make no network or model call.
- `inscribe hook --agent <name> <event>` reads hook JSON on stdin. Adapters turn that into one Event, secrets are scrubbed, and `trajectory.Normalize` writes Letta trajectory v1 rows to `trajectory_records` in the same transaction. Extractors upsert memories from events; they do not emit trajectory records.
- Memories use Inscribe fields (type, scope, key, confidence, status, evidence). Recall injects only `active` project memories plus global ones. Candidates, forgotten, stale, and superseded rows stay stored and are not injected.
- Prompt ranking stays local. The text grade is the floor; key, body, type, scope, agent, command, and the captured trajectory JSON add `score_model` weight only when they match the prompt better than the text. Confidence, a 30-day recency half-life, and scope then scale it. Prompts past 12 content words are scored in short windows, and each memory keeps its best window. Lines under the prompt threshold (default 0.35) are dropped. Session start and error lookup do not use that tree.
- Session start and session end spawn a detached `inscribe score train`, which labels finished-session injections and updates the eight local `score_model` weights.
- A session counts as finished at its `SessionEnd` event, or, checked at the next session start, when it has been silent for 1 hour or (Claude Code) no live process in `~/.claude/sessions/<pid>.json` claims it. That covers closed windows, crashes and stalled tabs. Any later event in the session reopens it.
- Session-end consolidation is on by default; `consolidate.auto = false` in `~/.inscribe/config.toml` turns it off. When enabled it spawns a detached `claude -p` review with `INSCRIBE_DISABLED=1` and skips sessions with fewer than 20 new events.
- Agent feedback is asked only by Claude Code, after a save, when at least 4 unasked recalled rows exist and no ask was made in the last 10 minutes. The MCP `feedback` tool labels those rows `agent` or `agent_wrong` at scale up to 0.5. The consolidation `rate` op labels `review` or `review_wrong` at up to 0.3. `wrong` adds a persistent penalty of 0.2 for project memories and 0.05 for global ones, subtracted from confidence at recall. `score train` treats these as per-row learning labels and holds sessions consolidation will review for up to 1 hour.

## Agent skills

### Issue tracker

Local markdown under `.scratch/<feature>/`. See `.agents/docs/agents/issue-tracker.md` (local).

### Triage labels

Five default labels. See `.agents/docs/agents/triage-labels.md` (local).

### Domain docs

Single-context. See `.agents/docs/agents/domain.md` (local).
