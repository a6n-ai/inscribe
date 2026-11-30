// Package inscribe is Inscribe's public API: capture events, recall memories, and
// manage them. Agents reach it through the CLI or by importing this package.
package inscribe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a6n-ai/inscribe/index"
	"github.com/a6n-ai/inscribe/internal/capture"
	"github.com/a6n-ai/inscribe/internal/config"
	"github.com/a6n-ai/inscribe/internal/consolidate"
	"github.com/a6n-ai/inscribe/internal/extract"
	"github.com/a6n-ai/inscribe/internal/feedback"
	"github.com/a6n-ai/inscribe/internal/graph"
	"github.com/a6n-ai/inscribe/internal/importer"
	"github.com/a6n-ai/inscribe/internal/recall"
	"github.com/a6n-ai/inscribe/internal/retention"
	"github.com/a6n-ai/inscribe/internal/scrub"
	"github.com/a6n-ai/inscribe/internal/stats"
	"github.com/a6n-ai/inscribe/internal/store"
	"github.com/a6n-ai/inscribe/model"
)

type (
	Event         = model.Event
	Memory        = model.Memory
	MemoryType    = model.MemoryType
	ScopeKind     = model.ScopeKind
	Line          = recall.Line
	Query         = recall.Query
	ListFilter    = store.ListFilter
	RecentSession = store.RecentSession
)

// Options selects the database and config. Empty Home means config.Home().
type Options struct {
	Home, Caller, Project string
	ReadOnly              bool
	// Index serves prompt recall from the in-memory index, kept in sync with the store.
	Index bool
	// Writer marks the gateway process that batches capture; it implies Index.
	Writer bool
}

// EventFilter selects events; zero values mean no filter.
type EventFilter struct {
	Session, Project string
	Kinds            []model.EventKind
	Since, Until     int64
	Limit            int
}

type Inscribe struct {
	store    *store.Store
	pipeline *capture.Pipeline
	cfg      config.Config
	index    *index.Index
	stamp    index.Stamp
	home     string
	readOnly bool
	// mu serializes index sync and snapshot save, which share stamp.
	mu sync.Mutex
	// droppedInjections counts injection rows skipped because the store was locked or unwritable.
	droppedInjections atomic.Int64
}

// Open opens the Inscribe database under o.Home with the config for o.Project.
func Open(o Options) (*Inscribe, error) {
	home := o.Home
	if home == "" {
		home = config.Home()
	}
	cfg, warns, err := config.Load(home, o.Project)
	if err != nil {
		return nil, err
	}
	logWarnings(home, warns)
	sc, err := scrub.New(cfg.Scrub.Patterns)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(home, "inscribe.db"), o.ReadOnly)
	if err != nil {
		return nil, err
	}
	reg := &extract.Registry{}
	for _, x := range extract.Defaults(o.Caller == "scout") {
		reg.Register(x)
	}
	h := &Inscribe{store: st, pipeline: &capture.Pipeline{Store: st, Scrub: sc, Extract: reg, Cfg: cfg}, cfg: cfg, home: home, readOnly: o.ReadOnly}
	if o.Index || o.Writer {
		if err := h.openIndex(); err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	return h, nil
}

// logWarnings appends config warnings to inscribe.log under home; a broken
// config never stops capture.
func logWarnings(home string, warns []string) {
	lines := make([]string, len(warns))
	for i, w := range warns {
		lines[i] = "config: " + w
	}
	appendLog(home, lines...)
}

// appendLog timestamps each line into inscribe.log under home, where a user
// looks for them; a failed write never stops the caller.
func appendLog(home string, lines ...string) {
	if len(lines) == 0 || os.MkdirAll(home, 0o700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(home, "inscribe.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the log path is under the user's INSCRIBE_HOME
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	ts := time.Now().Format(time.RFC3339)
	for _, l := range lines {
		fmt.Fprintf(f, "%s %s\n", ts, l)
	}
}

func (h *Inscribe) Close() error {
	return errors.Join(h.closeIndex(), h.store.Close())
}

// Scrub returns s with secrets redacted, as the stored events and memories are.
func (h *Inscribe) Scrub(s string) string {
	out, _ := h.pipeline.Scrub.Scrub(s)
	return out
}

// Capture stores e and what it implies. An event without a timestamp gets now.
func (h *Inscribe) Capture(ctx context.Context, e Event) error {
	if e.TS == 0 {
		e.TS = time.Now().UnixMilli()
	}
	err := h.pipeline.Capture(ctx, e)
	h.afterWrite()
	return err
}

// Prepare scrubs e and sets its digest and timestamp in place, as Capture will store them.
// Calling it before Capture lets the caller key recall by the stored digest.
func (h *Inscribe) Prepare(e *Event) {
	if e.TS == 0 {
		e.TS = time.Now().UnixMilli()
	}
	h.pipeline.Prepare(e)
}

// DroppedOutcomes counts score outcome rows not written because the store was locked.
func (h *Inscribe) DroppedOutcomes() int64 { return h.store.DroppedOutcomes() }

// DroppedInjections counts injection rows not written because the store was locked or unwritable.
func (h *Inscribe) DroppedInjections() int64 { return h.droppedInjections.Load() }

// RecordInjection stores one injection row. A locked, read-only or newer-schema
// store drops the row and counts it; the hook must not fail over bookkeeping.
func (h *Inscribe) RecordInjection(ctx context.Context, in store.InjectionInput) error {
	if h.store.HitLock() {
		h.droppedInjections.Add(1)
		return nil
	}
	err := h.store.Write(ctx, func(tx *store.Tx) error { return tx.InsertInjection(in) })
	if errors.Is(err, store.ErrLocked) || errors.Is(err, store.ErrReadOnly) || errors.Is(err, store.ErrSchemaNewer) {
		h.droppedInjections.Add(1)
		return nil
	}
	return err
}

// PromptIndex counts the session's prompts recorded before ts.
func (h *Inscribe) PromptIndex(session string, before int64) (int, error) {
	return h.store.PromptIndex(session, before)
}

// SessionLine summarizes the last 7 days of project's injections for session start.
func (h *Inscribe) SessionLine(project string) (string, error) {
	c, err := h.store.SessionLineCounts(project, time.Now().Add(-7*24*time.Hour).UnixMilli())
	if err != nil {
		return "", err
	}
	return stats.SessionLine(c), nil
}

// RecentSessions returns the latest sessions other than exclude, in any project.
func (h *Inscribe) RecentSessions(exclude string, limit int) ([]RecentSession, error) {
	return h.store.RecentSessions(exclude, limit)
}

func (h *Inscribe) Recall(ctx context.Context, q Query) ([]Line, error) {
	if h.index != nil {
		if err := h.syncIndex(); err != nil {
			return nil, err
		}
	}
	return recall.Recall(ctx, h.store, h.source(), h.cfg.Recall, q, time.Now())
}

// RememberOpt adds detail to a remembered lesson.
type RememberOpt func(payload map[string]any)

// WithWhy keeps the reason behind a lesson; it is stored in the memory body, not its text.
func WithWhy(why string) RememberOpt {
	return func(p map[string]any) { p["why"] = why }
}

// WithFiles ties a lesson to project-relative file paths.
func WithFiles(files []string) RememberOpt {
	return func(p map[string]any) { p["files"] = files }
}

// Remember stores text as a memory and returns its ID.
func (h *Inscribe) Remember(ctx context.Context, text string, t MemoryType, scope ScopeKind, project string, opts ...RememberOpt) (string, error) {
	payload := map[string]any{"text": text, "type": string(t), "scope": string(scope)}
	for _, o := range opts {
		o(payload)
	}
	err := h.Capture(ctx, Event{Agent: "cli", Session: "cli", Project: project, Kind: model.Remembered, Payload: payload})
	if err != nil {
		return "", err
	}
	// The extractor keys the memory by the scrubbed text, so look it up the same way.
	scrubbed, _ := h.pipeline.Scrub.Scrub(text)
	sum := sha256.Sum256([]byte(scrubbed))
	ms, err := h.store.ListMemories(store.ListFilter{Types: []model.MemoryType{t}, Key: hex.EncodeToString(sum[:]), Project: project, Limit: 1})
	if err != nil {
		return "", err
	}
	if len(ms) == 0 {
		return "", errors.New("inscribe: remembered text was not stored (database busy or event excluded)")
	}
	// Best effort: the lesson is saved either way, and the next graph build links files it missed.
	if files, _ := payload["files"].([]string); len(files) > 0 && scope == model.ProjectScope {
		_, _ = graph.LinkFiles(ctx, h.store, project, ms[0].ID, files)
	}
	return ms[0].ID, nil
}

// Forget marks a memory forgotten, or deletes it outright when purge is set.
func (h *Inscribe) Forget(ctx context.Context, id string, purge bool) error {
	err := h.store.Write(ctx, func(tx *store.Tx) error {
		if purge {
			return tx.DeleteMemory(id)
		}
		return tx.SetStatus(id, model.Forgotten)
	})
	h.afterWrite()
	// A purged memory's terms must not stay on disk until Close.
	if purge && err == nil && h.index != nil {
		return h.saveIndex()
	}
	return err
}

// Why returns the events that evidence a memory, oldest first.
func (h *Inscribe) Why(_ context.Context, id string) ([]Event, error) {
	return h.store.Evidence(id)
}

func (h *Inscribe) List(_ context.Context, f ListFilter) ([]Memory, error) {
	return h.store.ListMemories(f)
}

func (h *Inscribe) RegisterExtractor(x extract.Extractor) { h.pipeline.Extract.Register(x) }

func (h *Inscribe) QueryEvents(_ context.Context, f EventFilter) ([]Event, error) {
	return h.store.QueryEvents(f.Session, f.Project, f.Kinds, f.Since, f.Until, f.Limit)
}

// Retention prunes stored data under the [retention] settings. A dry run reports
// the counts and changes nothing.
func (h *Inscribe) Retention(ctx context.Context, dryRun bool) (retention.Report, error) {
	rep, err := retention.Apply(ctx, h.store, h.cfg.Retention, time.Now(), dryRun)
	h.afterWrite()
	return rep, err
}

// AutoRetention prunes when a prune is due and the settings are not paused. It
// reports whether it ran.
func (h *Inscribe) AutoRetention(ctx context.Context) (bool, error) {
	ran, err := retention.Auto(ctx, h.store, h.cfg.Retention, time.Now())
	h.afterWrite()
	if ran && err == nil {
		// After a prune, so the pages it freed go back to the disk.
		if vacuumed, cerr := h.store.Compact(ctx); cerr != nil {
			appendLog(h.home, fmt.Sprintf("retention: compact: %v", cerr))
		} else if vacuumed {
			appendLog(h.home, "retention: switched the database to incremental auto-vacuum")
		}
		rotateLog(h.home, logMax)
	}
	return ran, err
}

// logMax is the size at which inscribe.log moves to inscribe.log.1.
const logMax = 1 << 20

// rotateLog keeps one previous log: past max bytes, inscribe.log replaces
// inscribe.log.1 and the next line starts a new file.
func rotateLog(home string, max int64) {
	path := filepath.Join(home, "inscribe.log")
	if info, err := os.Stat(path); err == nil && info.Size() > max {
		_ = os.Rename(path, path+".1")
	}
}

// Consolidate reviews a session's new events through runner. A dry run returns
// the proposed ops without applying them.
func (h *Inscribe) Consolidate(ctx context.Context, session string, runner consolidate.Runner, dryRun bool) (consolidate.RunReport, error) {
	rep, err := consolidate.Run(ctx, h.store, h.cfg, h.Scrub, runner, session, dryRun)
	h.afterWrite()
	return rep, err
}

// Consolidation returns the consolidation settings in effect.
func (h *Inscribe) Consolidation() config.ConsolidateCfg { return h.cfg.Consolidate }

// StatsConfig returns the [stats] settings.
func (h *Inscribe) StatsConfig() config.StatsCfg { return h.cfg.Stats }

// Debug reports whether config.toml or INSCRIBE_DEBUG=1 turned on diagnostics.
func (h *Inscribe) Debug() bool { return h.cfg.Debug }

// SavedBy returns the memories that the event of session at ts, and the events derived from it, saved or updated.
func (h *Inscribe) SavedBy(session string, ts int64) ([]Memory, error) {
	return h.store.SavedBy(session, ts)
}

// DueConsolidations lists the agent's idle sessions that have enough new events to review.
func (h *Inscribe) DueConsolidations(agent string, now time.Time) ([]string, error) {
	return consolidate.Due(h.store, h.cfg, agent, now)
}

// Undo reverses a consolidation run, leaving alone any memory changed since.
func (h *Inscribe) Undo(ctx context.Context, runID string) (consolidate.UndoReport, error) {
	rep, err := consolidate.Undo(ctx, h.store, runID)
	h.afterWrite()
	return rep, err
}

// ImportReport is an import's summary plus what it added to the store.
type ImportReport struct {
	importer.Summary
	NewEvents, NewMemories, Redactions int
}

// ImportClaudeCode backfills events and memories from Claude Code transcripts.
func (h *Inscribe) ImportClaudeCode(ctx context.Context, o importer.Options) (ImportReport, error) {
	evBefore, memBefore, err := h.store.Counts()
	if err != nil {
		return ImportReport{}, err
	}
	redBefore := h.pipeline.Redactions.Load()
	sum, err := importer.ClaudeCode(ctx, o, h.Capture)
	if err != nil {
		return ImportReport{Summary: sum}, err
	}
	evAfter, memAfter, err := h.store.Counts()
	if err != nil {
		return ImportReport{Summary: sum}, err
	}
	return ImportReport{Summary: sum, NewEvents: evAfter - evBefore, NewMemories: memAfter - memBefore,
		Redactions: int(h.pipeline.Redactions.Load() - redBefore)}, nil
}

// ImportClaudeMem imports decisions and fixes from a claude-mem database. With
// DryRun it reads and counts only.
func (h *Inscribe) ImportClaudeMem(ctx context.Context, o importer.ClaudeMemOptions) (importer.ClaudeMemReport, error) {
	evs, rep, err := importer.ReadClaudeMem(ctx, o)
	if err != nil || o.DryRun {
		return rep, err
	}
	for _, e := range evs {
		if err := h.Capture(ctx, e); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// CaptureBatch stores evs in one transaction, as Capture does for each. An
// event without a timestamp gets now.
func (h *Inscribe) CaptureBatch(ctx context.Context, evs []Event) error {
	batch := slices.Clone(evs)
	for i := range batch {
		if batch[i].TS == 0 {
			batch[i].TS = time.Now().UnixMilli()
		}
	}
	err := h.pipeline.CaptureBatch(ctx, batch)
	h.afterWrite()
	return err
}

// OpenSessions lists sessions with no end time, newest first.
func (h *Inscribe) OpenSessions() ([]store.OpenSession, error) { return h.store.OpenSessions() }

// CloseSessions ends sessions whose agent stopped without a SessionEnd event.
func (h *Inscribe) CloseSessions(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	err := h.store.Write(ctx, func(tx *store.Tx) error { return tx.CloseSessions(ids) })
	h.afterWrite()
	return err
}

// StatsOptions selects the window and format of Stats. Days defaults to 7.
type StatsOptions struct {
	Days               int
	Project            string
	All, Explain, JSON bool
}

// Stats renders the value report as text, or as JSON when o.JSON is set.
func (h *Inscribe) Stats(ctx context.Context, o StatsOptions) (string, error) {
	r, err := h.StatsReport(ctx, o)
	if err != nil {
		return "", err
	}
	if o.JSON {
		b, err := json.MarshalIndent(r, "", "  ")
		return string(b) + "\n", err
	}
	return stats.Text(r, o.Explain), nil
}

// StatsReport computes the value report that Stats renders.
func (h *Inscribe) StatsReport(_ context.Context, o StatsOptions) (stats.Report, error) {
	days := o.Days
	if days <= 0 {
		days = 7
	}
	now := time.Now()
	w := store.Window{From: now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli(), To: now.UnixMilli() + 1, Project: o.Project}
	if o.All {
		w.Project = ""
	}
	return stats.Build(h.store, w, h.cfg.Stats, now)
}

// SessionInjectedIDs returns the memories already injected into session.
func (h *Inscribe) SessionInjectedIDs(session string) (map[string]bool, error) {
	return h.store.SessionInjectedIDs(session)
}

// SessionRows lists up to limit sessions, newest activity first.
func (h *Inscribe) SessionRows(limit int) ([]store.SessionRow, error) {
	return h.store.SessionRows(limit)
}

// SessionByID returns one session's row.
func (h *Inscribe) SessionByID(id string) (store.SessionRow, error) { return h.store.SessionByID(id) }

// SessionCaptured returns the memories session's events are evidence for.
func (h *Inscribe) SessionCaptured(session string) ([]string, error) {
	return h.store.SessionCaptured(session)
}

// window is the last days days, across every project.
func window(days int) store.Window {
	now := time.Now()
	return store.Window{From: now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli(), To: now.UnixMilli() + 1}
}

// HookRatings returns tokens and ratings per injecting hook over the last days days.
func (h *Inscribe) HookRatings(days int) ([]store.HookRating, error) {
	return h.store.HookRatings(window(days))
}

// UnhelpfulShown returns memories shown at least minShown times in the last days
// days that no rating there called helpful.
func (h *Inscribe) UnhelpfulShown(days, minShown, limit int) ([]store.ShownTally, error) {
	return h.store.UnhelpfulShown(window(days), minShown, limit)
}

// ReplayRatings rates command lines shown at session and subagent start in the
// last days days, from what each session ran next. Sessions active in the last
// hour are left for a later pass, so a line is not rated before it had its chance.
func (h *Inscribe) ReplayRatings(ctx context.Context, days int) (int, error) {
	now := time.Now()
	w := window(days)
	w.To = now.Add(-time.Hour).UnixMilli()
	return recall.Replay(ctx, h.store, w, now)
}

// Rate records a hand rating of a memory: "yes", "no", or "wrong", which also
// lowers the memory's confidence at recall the way an agent's "wrong" does.
func (h *Inscribe) Rate(ctx context.Context, id, answer string) error {
	m, err := h.store.GetMemory(id)
	if err != nil {
		return err
	}
	label := 0
	switch answer {
	case "yes":
		label = 1
	case "no", "wrong":
	default:
		return fmt.Errorf("rating %q is not yes, no or wrong", answer)
	}
	return h.store.Write(ctx, func(tx *store.Tx) error {
		if answer == "wrong" {
			if err := tx.AddPenalty(id, feedback.Penalty(*m)); err != nil {
				return err
			}
		}
		return tx.InsertRating(id, store.UserSession, "", store.ReasonUser, label, time.Now().UnixMilli())
	})
}

// summariesSinceKey holds when session summaries started. Sessions that ended
// before it never get one: summaries start with the install, not backfilled.
const summariesSinceKey = "session_summaries_since"

// SummarizeSessions writes a session summary memory for up to limit sessions
// that ended since summaries started and have none, from their events alone.
func (h *Inscribe) SummarizeSessions(ctx context.Context, now time.Time, limit int) (int, error) {
	since, ok, err := h.store.GetMeta(summariesSinceKey)
	if err != nil {
		return 0, err
	}
	if !ok {
		since = strconv.FormatInt(now.UnixMilli(), 10)
		return 0, h.store.Write(ctx, func(tx *store.Tx) error { return tx.SetMeta(summariesSinceKey, since) })
	}
	from, err := strconv.ParseInt(since, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s = %q: %w", summariesSinceKey, since, err)
	}
	ids, err := h.store.UnsummarizedSessions(from, limit)
	if err != nil {
		return 0, err
	}
	var ms []*Memory
	for _, id := range ids {
		evs, err := h.store.EventsIn(id, 0, math.MaxInt64)
		if err != nil {
			return 0, err
		}
		if m, ok := extract.SessionSummary(evs); ok {
			ms = append(ms, m)
		}
	}
	if len(ms) == 0 {
		return 0, nil
	}
	err = h.store.Write(ctx, func(tx *store.Tx) error {
		for _, m := range ms {
			if _, err := tx.UpsertMemory(m, nil, 0); err != nil {
				return err
			}
		}
		return nil
	})
	h.afterWrite()
	return len(ms), err
}

// RecallConfig returns the effective [recall] settings.
func (h *Inscribe) RecallConfig() config.RecallCfg { return h.cfg.Recall }

// GetMemory returns the memory with id, or an error when there is none.
func (h *Inscribe) GetMemory(id string) (*Memory, error) { return h.store.GetMemory(id) }

// MemoryOutcomes returns how often a memory was shown and rated, with its newest rows.
func (h *Inscribe) MemoryOutcomes(id string, limit int) ([]store.MemoryOutcome, int, int, int, error) {
	return h.store.MemoryOutcomes(id, limit)
}

// IngestUsage reads Claude Code token usage for up to limit finished sessions.
func (h *Inscribe) IngestUsage(ctx context.Context, limit int) (int, error) {
	return stats.IngestUsage(h.store, limit, time.Now())
}
