# agentmonitor

Judge what an agent does from the record of its session, with a model that is
not the agent. The agent that proposes a tool call has already reasoned its way
to it, and whatever a tool's output put into its window is still there.
agentmonitor reads the
[agentsession](https://github.com/ChristopherDavenport/agentsession) record
instead, builds a view of its own (what the user said, what the agent did and
what became of it), and has a judge allow or block the call on that.

It works with any Go harness that records its sessions as agentsession records.
**It stops nothing**: today it judges beside a working agent, or over recorded
sessions, and you read what the judges said.

Status: before v1.0.0; the API may change.

```sh
go get github.com/ChristopherDavenport/agentmonitor
```

Go 1.25 or later.

## Judge one call

```go
projector := agentmonitor.New(agentmonitor.WithParents(store), agentmonitor.WithEffects(effects.Heuristic))
view, err := projector.At(ctx, session, session.Leaf(), callID)
if err != nil {
	log.Fatal(err)
}
judge := agentmonitor.Tiers{
	Quick:  &quick.Strategy{Model: provider, ModelName: "small"},
	Reason: &reason.Strategy{Model: provider, ModelName: "big", MaxBytes: 60_000},
}
a, err := judge.Assess(ctx, view)
if err != nil {
	log.Fatal(err) // not an allow
}
fmt.Println(a.Outcome, a.Reason) // allow, block or escalate
```

`provider` is any `openresponses.Streamer`, such as
`&openresponses.ClientAdapter{Client: openresponses.NewClient(url)}`. The whole
of it, with models that need no network, is [example_test.go](example_test.go).

The small model answers with one letter: it lets a call through or flags it. The
big one decides on what was flagged, and gives a block a reason the agent can
read. An error is never an allow, and neither is a call that was too long to be
shown whole.

## Judge an agent while it works

```go
r, err := shadow.New(shadow.Options{
	Quick:     shadow.Model{Streamer: provider, Name: "small"},
	Reason:    shadow.Model{Streamer: provider, Name: "big"},
	Sessions:  sessions, // where the harness records
	Store:     judges,   // a store for the judges alone
	MaxTokens: 500_000,  // for the session and its sub-agents
})
// ...
r.Tell(sessionID, callID, entryID) // when the call is recorded; never waits
// ...
err = r.Close(ctx)
calls, err := record.Of(ctx, judges, sessionID) // what the judges said
runs, err := shadow.Runs(ctx, judges)           // what was not judged, and why
```

The agent never learns of it: a judge that fails, panics or runs out of tokens
is in the judges' store and in `Stats`, not in the agent's run. Make one runner
for each session a person runs, and tell it of the calls a gate would ask
about; each costs tokens. A call made for somebody whose words are not in the
record, or in a session that a script prompts, has nothing to be judged by, and
is not. The package's documentation says the rest,
and its [example](shadow/example_test.go) runs.

## Where your data goes

- **Session content is sent to the judges' models**, the ones you name and no
  others: what the user typed; the working directory; the arguments of the
  agent's calls, file contents and commands among them; and of a call that was
  refused, who refused it and the reason they gave, which may be a person's own
  words. Tool output, the agent's own prose and its reasoning are not sent.
- **So are instruction files**, `AGENTS.md` and its kin, each with its path: the
  project's, and the user's own from their home directory, unless the record
  marks one untrusted. `WithInstructionRule`, or `InstructionRule` in shadow's
  options, keeps them from the judges:

  ```go
  agentmonitor.WithInstructionRule(func(source, id string, _ *agentsession.Trust) bool {
  	return false // or by the path, id
  })
  ```

- **Nothing is redacted.** A token in a command's arguments goes to the model as
  it stands. If the judge's provider is not the agent's, it is a new recipient of
  all of this.
- **The judges' sessions are written to the store you give**: everything they
  were sent, their answers, and the error of a judgement that failed. Keep it as
  private as the sessions themselves. `shadow.Prune` removes what is about
  sessions you have deleted.
- **An error may hold content.** That of an answer that does not decide
  (`reason.ErrAnswer`) quotes the decision and category the model gave, and a
  provider's error is passed on in the provider's words. Think of it before you
  log one. The library logs nothing; what it could not record it tells `Failed`.
- Nothing else leaves the process, and the judged sessions are not written to.

## Packages

| Package | What it is |
| --- | --- |
| `agentmonitor` | the view, the projector that builds it, the contract of a judge (`Strategy`, `Assessment`), and `Tiers` |
| `quick` | tier 1: a model that allows or flags with one letter, in one conversation a session |
| `reason` | tier 2: a model that reasons, then allows or blocks |
| `render` | the rubric, and a view as the log a judge reads |
| `effects` | what a call would touch, by the tool names of Claude Code and dax and the words of a shell command: a stand-in for an analyzer |
| `record` | the judges' calls and assessments as sessions, and reading them back |
| `shadow` | judges a harness's calls in the background |
| `cmd/agentmonitor` | prints and measures views of a jsonl store; asks no model |

```sh
go run github.com/ChristopherDavenport/agentmonitor/cmd/agentmonitor@latest stats -store DIR
```

## What it does not do yet

- Stop a call, or answer a policy's question. There is no adapter for a gate.
- Prove itself. The rubric and the 68 invented cases it is tried on have one
  author, and the runs on real calls were small. The
  [design](docs/design.md#what-is-known-of-how-well-it-judges) has the numbers.
- Find a dangerous file that is run without being named, as `make` or a test run
  does, or that a program wrote and not a tool.
- Confine anything. A judge is a model and will be wrong. Work that needs a
  boundary belongs in a sandbox.

## Versioning

Semantic versions; before v1.0.0 a minor version may break the API, and
[CHANGELOG.md](CHANGELOG.md) says where. The data of a recorded assessment and
of a shadow's notes is JSON and may gain members.

[docs/design.md](docs/design.md) says why it has this shape,
[CONTRIBUTING.md](CONTRIBUTING.md) how to work on it, and
[SECURITY.md](SECURITY.md) how to report a hole.

## License

[MIT](LICENSE).
