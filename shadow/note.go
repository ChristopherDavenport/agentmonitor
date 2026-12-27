package shadow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/ChristopherDavenport/agentsession"
)

// NoteNS is the namespace of a [Note]'s custom entry.
const NoteNS = "agentmonitor:shadow"

// The events of a [Note].
const (
	// Began is written before the first call is judged. A run whose last
	// note it is ended without a [Runner.Close] that could finish, or goes
	// on still: what it did not judge is not known.
	Began = "began"
	// Stopped is written when judging stops: [Stats.Stopped] says why.
	Stopped = "stopped"
	// Closed is the last.
	Closed = "closed"
)

// Note is what a runner writes of itself into the judges' store, in a
// session of its own, so that the calls it did not judge are not missing
// without a word.
type Note struct {
	Event string `json:"event"`
	// By names the tiers.
	By string `json:"by"`
	// Stats are the counts so far.
	Stats Stats `json:"stats"`
	// Sessions are those it was told of a call of so far, sorted: a
	// session's and those of its sub-agents.
	Sessions []string `json:"sessions,omitempty"`
	// Unjudged counts the calls dropped, or told of after judging stopped,
	// by session. No assessment is recorded for them.
	Unjudged map[string]int `json:"unjudged,omitempty"`
}

// Run is a runner's own account of its run.
type Run struct {
	// Session is the session in the judges' store that holds the notes.
	Session string
	Began   time.Time
	// Last is the latest note.
	Last Note
}

// noteHeader marks a session of notes, for [Runs] to find.
var noteHeader = map[string]json.RawMessage{NoteNS: json.RawMessage("true")}

// Judges is a judges' store as [Runs] reads it.
type Judges interface {
	agentsession.Reader
	List(ctx context.Context, f agentsession.ListFilter) iter.Seq2[agentsession.Summary, error]
}

// Runs returns the runs recorded in the judges' store, the newest first.
func Runs(ctx context.Context, judges Judges) ([]Run, error) {
	var out []Run
	var errs []error
	for sum, err := range judges.List(ctx, agentsession.ListFilter{Extra: noteHeader}) {
		if err != nil {
			return nil, err
		}
		run, err := runOf(ctx, judges, sum.Header.ID)
		if err != nil {
			errs = append(errs, err)
		}
		if run.Last.Event != "" {
			out = append(out, run)
		}
	}
	return out, errors.Join(errs...)
}

// runOf is the run whose notes the session id of the judges' store holds. With
// an error it is what could be read of it.
func runOf(ctx context.Context, judges Judges, id string) (Run, error) {
	s, err := judges.Read(ctx, id)
	if err != nil {
		return Run{}, err
	}
	run := Run{Session: s.ID(), Began: s.Header().CreatedAt}
	var errs []error
	for _, e := range s.Path(s.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != NoteNS {
			continue
		}
		var n Note
		if err := json.Unmarshal(c.Data, &n); err != nil {
			errs = append(errs, fmt.Errorf("shadow: entry %s: %w", c.Base().ID, err))
			continue
		}
		run.Last = n
	}
	return run, errors.Join(errs...)
}

// note writes a note of event, in the session of the first.
func (r *Runner) note(event string) {
	r.mu.Lock()
	n := Note{Event: event, By: r.tiers.Name(), Stats: r.stats, Sessions: slices.Sorted(maps.Keys(r.toldOf)), Unjudged: maps.Clone(r.unjudged)}
	r.mu.Unlock()
	err := guard(func() error {
		data, err := json.Marshal(n)
		if err != nil {
			return err
		}
		ctx := context.Background() // a note is written though the run was cut off
		if r.notes == "" {
			s, err := r.recorder.Store.Create(ctx, agentsession.Header{Extra: maps.Clone(noteHeader)})
			if err != nil {
				return err
			}
			r.notes = s.ID()
		}
		_, err = r.recorder.Store.Append(ctx, r.notes, &agentsession.CustomEntry{NS: NoteNS, Data: data})
		return err
	})
	if err != nil {
		r.failed(fmt.Errorf("shadow: note that the run %s: %w", event, err))
	}
}
