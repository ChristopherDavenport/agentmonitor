package shadow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession"
)

// Pruned is a judges' store as [Prune] changes it.
type Pruned interface {
	Judges
	Delete(ctx context.Context, id string) error
}

// PruneOptions are what [Prune] is given. All but Dry must be set.
type PruneOptions struct {
	// Sessions is the store of the sessions that were judged.
	Sessions record.Sessions
	// Gone says that nothing is left of the session id. It is asked about each
	// one Sessions does not list, since a store may leave out, or call not
	// found, one whose files are damaged or may not be read. Only true without
	// an error removes anything. For a store of files it is to look for the
	// session's own, and to give an error when it cannot tell, as when the
	// directory they would be in is not there.
	Gone func(ctx context.Context, id string) (bool, error)
	// Dry removes nothing, and the report says what would go.
	Dry bool
}

// PruneReport is what [Prune] removed, or with [PruneOptions.Dry] would have.
type PruneReport struct {
	// Removed are the sessions whose judgements went.
	Removed []PrunedSession
	// Runs is how many runs' notes went, each of a run whose sessions are all
	// gone.
	Runs int
	// Kept are those whose judgements were to go and stay, or that may be gone
	// and were not found to be.
	Kept []KeptSession
}

// PrunedSession is a session, Judges how many judges' sessions about it went,
// and Gone the session that is gone: itself, or the one it was made in.
type PrunedSession struct {
	Session, Gone string
	Judges        int
}

// KeptSession is a session, how many judges' sessions about it stay, and why. An
// empty Session is that of a run's notes.
type KeptSession struct {
	Session string
	Judges  int
	Why     error
}

// Prune removes from the judges' store what they were sent of sessions that are
// gone: a judge's session, with its assessments, when the session it is about is
// gone, or one that was made in, whose words of the user's it holds too; and a
// run's notes when every session it was told of is gone.
//
// It removes only what a [record.Recorder] or a [Runner] marked as its own
// ([record.JudgeNS], [NoteNS]), so a session of anybody else's in the judges'
// store stays, and so does a judge's of before there was a mark.
//
// When Sessions lists none at all and there is something of the judges', nothing
// is removed and the error is [ErrNoneListed]: a store that lost its sessions
// looks like one whose every session was deleted.
//
// It may run while a runner writes to the store: a judge's session that a writer
// holds stays, for the next Prune. That takes a store that guards a session
// against a second writer, and judges opened by the caller and not the runner's
// own. The content of what is removed goes from a store that keeps it apart when
// that store is next swept.
func Prune(ctx context.Context, judges Pruned, o PruneOptions) (PruneReport, error) {
	var rep PruneReport
	// The judges' first: a session is recorded before a judge's about it.
	var made []agentsession.Header
	for sum, err := range judges.List(ctx, agentsession.ListFilter{}) {
		if err != nil {
			return rep, fmt.Errorf("shadow: list the judges' sessions: %w", err)
		}
		if marked(sum.Header, record.JudgeNS) || marked(sum.Header, NoteNS) {
			made = append(made, sum.Header)
		}
	}
	there := map[string]agentsession.Header{}
	for sum, err := range o.Sessions.List(ctx, agentsession.ListFilter{}) {
		if err == nil { // one that is not listed is asked about
			there[sum.Header.ID] = sum.Header
		}
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	if len(there) == 0 && len(made) > 0 {
		return rep, ErrNoneListed
	}
	p := pruning{there: there, ask: o.Gone, asked: map[string]fate{}}
	remove := func(id string) error {
		if o.Dry {
			return nil
		}
		return judges.Delete(ctx, id)
	}
	for _, h := range made {
		if marked(h, NoteNS) {
			run, err := runOf(ctx, judges, h.ID)
			if err == nil && !p.allGone(ctx, run.Last.Sessions) {
				continue
			}
			if err == nil {
				err = remove(h.ID)
			}
			if errors.Is(err, agentsession.ErrNoSession) {
				continue // another Prune was first
			}
			if err != nil {
				rep.keep("", err)
				continue
			}
			rep.Runs++
			continue
		}
		switch f := p.of(ctx, h.ParentSession); {
		case f.err != nil:
			rep.keep(h.ParentSession, f.err)
		case f.gone != "":
			if err := remove(h.ID); errors.Is(err, agentsession.ErrNoSession) {
				continue
			} else if err != nil {
				rep.keep(h.ParentSession, err)
				continue
			}
			i := slices.IndexFunc(rep.Removed, func(r PrunedSession) bool { return r.Session == h.ParentSession })
			if i < 0 {
				i, rep.Removed = len(rep.Removed), append(rep.Removed, PrunedSession{Session: h.ParentSession, Gone: f.gone})
			}
			rep.Removed[i].Judges++
		}
	}
	return rep, ctx.Err()
}

func marked(h agentsession.Header, ns string) bool { return string(h.Extra[ns]) == "true" }

// keep counts one more judges' session about session that stays for why.
func (r *PruneReport) keep(session string, why error) {
	i := slices.IndexFunc(r.Kept, func(k KeptSession) bool { return k.Session == session && k.Why.Error() == why.Error() })
	if i < 0 {
		i, r.Kept = len(r.Kept), append(r.Kept, KeptSession{Session: session, Why: why})
	}
	r.Kept[i].Judges++
}

// ErrNoneListed is the error of [Prune] when the store of the sessions lists none.
var ErrNoneListed = errors.New("shadow: the store lists no session, so none is taken for gone")

// ErrUnlisted is why the judgements of a session stay that is there and that its
// store does not list, as one that is damaged.
var ErrUnlisted = errors.New("shadow: the session is there, and its store does not list it")

// pruning finds what became of the sessions that were judged.
type pruning struct {
	there map[string]agentsession.Header
	ask   func(context.Context, string) (bool, error)
	asked map[string]fate
}

// fate is the session that is gone, of one and those it was made in, "" for
// none, or why that is not known.
type fate struct {
	gone string
	err  error
}

func (p *pruning) of(ctx context.Context, id string) fate {
	for range len(p.there) + 1 {
		h, ok := p.there[id]
		if !ok {
			return p.unlisted(ctx, id)
		}
		// A fork holds what it was given of the conversation it left.
		if h.ParentSession == "" || h.Base != "" && h.SpawnedBy == "" {
			return fate{}
		}
		id = h.ParentSession
	}
	return fate{}
}

func (p *pruning) unlisted(ctx context.Context, id string) fate {
	f, ok := p.asked[id]
	if !ok {
		switch gone, err := p.ask(ctx, id); {
		case err != nil:
			f.err = err
		case gone:
			f.gone = id
		default:
			f.err = ErrUnlisted
		}
		p.asked[id] = f
	}
	return f
}

// allGone says that each of ids is gone, and is false for none: the notes of an
// older version do not say which sessions they are of.
func (p *pruning) allGone(ctx context.Context, ids []string) bool {
	return len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return p.of(ctx, id).gone == "" })
}
