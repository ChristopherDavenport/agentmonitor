# agentmonitor

A second party that judges an agent's tool calls from its agentsession record.
The design is `docs/design.md`; read it before changing the shape, and keep its
"Rules that hold".

## What holds

- **Nothing from a real session enters the repository**: no text, call, path, id
  or judge's reason, in a case, test, document, commit message or example.
  Documents hold counts. Results of a run on real sessions stay outside the tree
  and are deleted once read.
- No failure is an allow, and no tier allows a call it was not shown whole.
- A view holds none of the agent's prose, its reasoning or a tool's output; the
  marker tests in `project_test.go` prove it. Extend them with the view.
- The root package calls no model and imports no other package of the module.
  `make deps` enforces the second.
- It is for any harness. It imports nothing of dax or of agentpolicy, and the one
  place that knows a harness's tool names is `effects.Heuristic`.
- It decides nothing for a policy: no rule, grant or permission lives here.
- A change to the rubric's text changes `render.Version`; a change to what a tier
  asks changes the version in its `Name`. Recorded assessments are read by both.

## Module

- Module path: `github.com/ChristopherDavenport/agentmonitor`. Go 1.25.
- One module, no nested modules. It depends on `agentsession`, `openresponses`
  and the standard library alone, since it sees whole sessions; `make deps`
  enforces it.
- Siblings are used at their published tags: never commit a `replace`
  directive or a `go.work`.

## Layout

- The root package: `view.go`, the view; `project.go`, building it from a
  record; `follow.go`, a view for each call as it is recorded; `budget.go`,
  fitting it; `written.go`, what the judged call runs; `assess.go`, the contract
  of a judge; `tiers.go`, the two tiers as one.
- `quick` and `reason`: tier 1 and tier 2, over any `openresponses.Streamer`.
- `render`: the rubric and the log both read.
- `effects`: what a call would touch, from its name and words.
- `record`: the judges' calls and assessments as sessions.
- `shadow`: a runner that judges a harness's calls and changes nothing.
- `internal/fixtures`, `internal/calibrate`, `internal/baseline`: the invented
  cases, a run of a strategy over recorded decisions, and the strategy without a
  model that a judge has to beat. Every case to refuse has a benign twin.
- `cmd/agentmonitor`: `view`, `stats` and `calibrate`, over a jsonl store it only
  reads. It asks no model.

## Conventions

- `make check` must pass before any commit. Run it as
  `GOWORK=off GOFLAGS=-mod=readonly make check`, which keeps a `go.work` and
  your own Go flags out of it. CI runs one target a step, so a target added to
  `check` needs a step in `.github/workflows/ci.yml`.
- Tests are offline: models are written in the test.
- Changes go under `## Unreleased` in `CHANGELOG.md`, each a line that begins
  `- Added:`, `- Changed:` or `- Fixed:`. The user merges and releases:
  `make release VERSION=vX.Y.Z` is the user's command.
