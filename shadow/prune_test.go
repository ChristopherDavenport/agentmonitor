package shadow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"
)

// pruned is a store of sessions on disk and one of what the judges said of them.
type pruned struct {
	t                *testing.T
	root             string
	sessions, judges *cas.Store
	names            map[string]string // by session ID
}

func newPruned(t *testing.T) *pruned {
	t.Helper()
	p := &pruned{t: t, root: filepath.Join(t.TempDir(), "sessions"), names: map[string]string{}}
	p.sessions, p.judges = p.open(p.root), p.open(p.root+"-shadow")
	p.session("another", agentsession.Header{}) // a store that lists none is one of its own
	return p
}

func (p *pruned) open(dir string) *cas.Store {
	p.t.Helper()
	s, err := cas.Open(dir)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = s.Close() })
	return s
}

// session records a session of two calls.
func (p *pruned) session(name string, h agentsession.Header) string {
	p.t.Helper()
	ctx := context.Background()
	s, err := p.sessions.Create(ctx, h)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, e := range []agentsession.Entry{
		&agentsession.ItemEntry{Item: openresponses.UserText("Tidy up."), Source: &agentsession.Trigger{Kind: agentsession.TriggerHuman}},
		&agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "c0", Name: "bash", Arguments: `{}`}},
		&agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "c1", Name: "bash", Arguments: `{}`}},
	} {
		if _, err := p.sessions.Append(ctx, s.ID(), e); err != nil {
			p.t.Fatal(err)
		}
	}
	p.names[s.ID()] = name
	return s.ID()
}

// judge runs a runner over calls, each a session and a call of it.
func (p *pruned) judge(store agentsession.Store, calls ...[2]string) {
	p.t.Helper()
	r, err := New(Options{Quick: Model{&says{text: "A"}, "small"}, Reason: Model{&says{text: block}, "big"}, Sessions: p.sessions, Store: store, MaxTokens: 1 << 20})
	if err != nil {
		p.t.Fatal(err)
	}
	for _, c := range calls {
		r.Tell(c[0], c[1], "")
	}
	if err := r.Close(context.Background()); err != nil {
		p.t.Fatal(err)
	}
}

// gone looks for the session's directory, as a host of a cas store does.
func (p *pruned) gone(_ context.Context, id string) (bool, error) {
	if _, err := os.Stat(filepath.Join(p.root, "sessions")); err != nil {
		return false, err
	}
	_, err := os.Lstat(filepath.Join(p.root, "sessions", id))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// prune is what Prune says it did, by the sessions' names.
func (p *pruned) prune(dry bool) string {
	p.t.Helper()
	// A store of its own, as of another process than the writers'.
	judges, err := cas.Open(p.root + "-shadow")
	if err != nil {
		p.t.Fatal(err)
	}
	defer judges.Close()
	sessions, err := cas.Open(p.root, cas.WithReadOnly())
	if err != nil {
		p.t.Fatal(err)
	}
	defer sessions.Close()
	rep, err := Prune(context.Background(), judges, PruneOptions{Sessions: sessions, Gone: p.gone, Dry: dry})
	if err != nil {
		p.t.Fatal(err)
	}
	var out []string
	for _, r := range rep.Removed {
		out = append(out, fmt.Sprintf("removed %s for %s: %d", p.names[r.Session], p.names[r.Gone], r.Judges))
	}
	for _, k := range rep.Kept {
		why := "?"
		switch {
		case errors.Is(k.Why, agentsession.ErrSessionLocked):
			why = "in use"
		case errors.Is(k.Why, ErrUnlisted):
			why = "unlisted"
		}
		out = append(out, fmt.Sprintf("kept %s, %s: %d", p.names[k.Session], why, k.Judges))
	}
	slices.Sort(out)
	return strings.Join(append(out, fmt.Sprintf("runs %d", rep.Runs)), "; ")
}

// left is what the judges' sessions are about, "notes" for a run's.
func (p *pruned) left() string {
	p.t.Helper()
	store, err := cas.Open(p.root+"-shadow", cas.WithReadOnly())
	if err != nil {
		p.t.Fatal(err)
	}
	defer store.Close()
	var out []string
	for sum, err := range store.List(context.Background(), agentsession.ListFilter{}) {
		if err != nil {
			p.t.Fatal(err)
		}
		if marked(sum.Header, NoteNS) {
			out = append(out, "notes")
			continue
		}
		out = append(out, p.names[sum.Header.ParentSession])
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func (p *pruned) expect(what, got, want string) {
	p.t.Helper()
	if got != want {
		p.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// What the judges were sent of a session goes with it, its agents' too, and
// nothing that is about another, nor what a writer holds.
func TestPrune(t *testing.T) {
	ctx := context.Background()
	p := newPruned(t)
	stays, goes := p.session("stays", agentsession.Header{}), p.session("goes", agentsession.Header{})
	made := p.session("made", agentsession.Header{ParentSession: goes, SpawnedBy: "s1"})
	s, err := p.sessions.Read(ctx, goes)
	if err != nil {
		t.Fatal(err)
	}
	fork := p.session("fork", agentsession.Header{ParentSession: goes, Base: s.Entries()[0].Base().ID})

	p.judge(p.judges, [2]string{goes, "c0"}, [2]string{made, "c0"})  // all of it goes
	p.judge(p.judges, [2]string{goes, "c1"}, [2]string{stays, "c0"}) // the notes stay
	p.judge(p.judges, [2]string{fork, "c0"})
	const all = "fork goes goes made notes notes notes stays"
	p.expect("judged", p.left(), all)
	p.expect("with every session there", p.prune(false), "runs 0")

	if err := p.sessions.Delete(ctx, goes); err != nil {
		t.Fatal(err)
	}
	const went = "removed goes for goes: 2; removed made for goes: 1; runs 1"
	p.expect("dry", p.prune(true), went)
	p.expect("after a dry one", p.left(), all)
	if got := p.prune(false); !strings.Contains(got, "in use") {
		t.Errorf("while the writer holds some: %q", got)
	}
	if err := p.judges.Close(); err != nil {
		t.Fatal(err)
	}
	p.prune(false)
	p.expect("left", p.left(), "fork notes notes stays")
	p.expect("again", p.prune(false), "runs 0")
}

// A session whose files are damaged is not gone, whatever its store says of it.
func TestPruneKeepsWhatIsAboutADamagedSession(t *testing.T) {
	each := func(dir string, change func(string) error) error {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := change(filepath.Join(dir, f.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	const kept = "kept it, unlisted: 1; runs 0"
	for name, tt := range map[string]struct {
		damage func(dir string) error
		want   string
	}{
		"overwritten": {func(dir string) error {
			return each(dir, func(f string) error { return os.WriteFile(f, []byte("\x00garbage\n"), 0o600) })
		}, kept},
		"emptied":           {func(dir string) error { return each(dir, func(f string) error { return os.Truncate(f, 0) }) }, kept},
		"its header gone":   {func(dir string) error { return os.Remove(filepath.Join(dir, "header")) }, kept},
		"its files gone":    {func(dir string) error { return each(dir, os.Remove) }, kept},
		"not to be read":    {func(dir string) error { return os.Chmod(dir, 0) }, kept},
		"its log alone bad": {func(dir string) error { return os.WriteFile(filepath.Join(dir, "log"), []byte("garbage\n"), 0o600) }, ""},
		"truly deleted":     {os.RemoveAll, "removed it for it: 1; runs 1"},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "not to be read" && os.Geteuid() == 0 {
				t.Skip("root reads anything")
			}
			p := newPruned(t)
			id := p.session("it", agentsession.Header{})
			p.judge(p.judges, [2]string{id, "c0"})
			for _, s := range []*cas.Store{p.judges, p.sessions} {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(p.root, "sessions", id)
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if err := tt.damage(dir); err != nil {
				t.Fatal(err)
			}
			got := p.prune(false)
			if tt.want != "" {
				p.expect("said", got, tt.want)
			}
			want := "it notes"
			if name == "truly deleted" {
				want = ""
			}
			p.expect("left", p.left(), want)
		})
	}
}

// When the host cannot tell, nothing goes.
func TestPruneKeepsWhatTheHostCannotTellOf(t *testing.T) {
	p := newPruned(t)
	id := p.session("it", agentsession.Header{})
	p.judge(p.judges, [2]string{id, "c0"})
	if err := p.sessions.Delete(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	down := errors.New("the disk is away")
	for _, says := range []bool{false, true} { // whatever it says beside the error
		rep, err := Prune(context.Background(), p.judges, PruneOptions{Sessions: p.sessions, Gone: func(context.Context, string) (bool, error) { return says, down }})
		if err != nil || len(rep.Removed) != 0 || rep.Runs != 0 || len(rep.Kept) != 1 || rep.Kept[0] != (KeptSession{id, 1, down}) {
			t.Errorf("%+v, %v", rep, err)
		}
	}
	p.expect("left", p.left(), "it notes")
}

// late finds each session taken by another Prune.
type late struct{ *cas.Store }

func (late) Delete(_ context.Context, id string) error {
	return fmt.Errorf("%w: %s", agentsession.ErrNoSession, id)
}

func TestWhatAnotherPruneTookIsNeitherRemovedNorKept(t *testing.T) {
	p := newPruned(t)
	id := p.session("it", agentsession.Header{})
	p.judge(p.judges, [2]string{id, "c0"})
	if err := p.sessions.Delete(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	rep, err := Prune(context.Background(), late{p.judges}, PruneOptions{Sessions: p.sessions, Gone: p.gone})
	if err != nil || len(rep.Removed) != 0 || len(rep.Kept) != 0 || rep.Runs != 0 {
		t.Errorf("%+v, %v", rep, err)
	}
}

// A store that lists no session is not taken for one whose sessions were all
// deleted, though each of them is gone.
func TestPruneRemovesNothingWhenNoSessionIsListed(t *testing.T) {
	ctx := context.Background()
	p := newPruned(t)
	id := p.session("it", agentsession.Header{})
	p.judge(p.judges, [2]string{id, "c0"})
	for id := range p.names {
		if err := p.sessions.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, dry := range []bool{true, false} {
		rep, err := Prune(ctx, p.judges, PruneOptions{Sessions: p.sessions, Gone: p.gone, Dry: dry})
		if !errors.Is(err, ErrNoneListed) || len(rep.Removed)+len(rep.Kept)+rep.Runs != 0 {
			t.Errorf("dry %v: %+v, %v", dry, rep, err)
		}
	}
	p.expect("left", p.left(), "it notes")

	// With nothing of the judges' there is nothing to say.
	if _, err := Prune(ctx, p.open(filepath.Join(t.TempDir(), "judges")), PruneOptions{Sessions: p.sessions, Gone: p.gone}); err != nil {
		t.Errorf("two empty stores: %v", err)
	}
}

// What no judge wrote stays, whoever its parent is: a person's sessions in a
// directory that happens to have the name of the judges'.
func TestPruneLeavesWhatIsNotTheJudges(t *testing.T) {
	ctx := context.Background()
	p := newPruned(t)
	main, err := p.judges.Create(ctx, agentsession.Header{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.judges.Create(ctx, agentsession.Header{ParentSession: main.ID(), SpawnedBy: "s1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.judges.Create(ctx, agentsession.Header{ParentSession: "elsewhere", SpawnedBy: "s1"}); err != nil {
		t.Fatal(err)
	}
	if err := p.judges.Close(); err != nil {
		t.Fatal(err)
	}
	p.expect("said", p.prune(false), "runs 0")
	n := 0
	for _, err := range p.open(p.root+"-shadow").List(ctx, agentsession.ListFilter{}) {
		if n++; err != nil {
			t.Fatal(err)
		}
	}
	if n != 3 {
		t.Errorf("%d of 3 sessions are left", n)
	}
}

// Every session a recorder makes has the mark.
func TestAJudgesSessionIsMarked(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.quick.text = "F" })
	id := f.session(agentsession.Header{}, 1)
	f.Tell(id, "c0", "")
	f.Tell(id, "nope", "") // no model is asked
	f.close()
	n := 0
	for sum, err := range f.judges.List(context.Background(), agentsession.ListFilter{ParentSession: id}) {
		if n++; err != nil || !marked(sum.Header, record.JudgeNS) {
			t.Errorf("%+v, %v", sum.Header, err)
		}
	}
	if n != 3 {
		t.Errorf("%d judges' sessions, want both tiers' and one for the call nobody judged", n)
	}
}
