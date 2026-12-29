# Changelog

All user-visible changes to this library. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
uses [Semantic Versioning](https://semver.org/); before v1.0.0 minor
versions may break the API.

## v0.0.3 - 2026-12-29

- **Breaking.** The module requires Go 1.26 (was 1.25), as openresponses
  does from v0.0.28. A module that requires this one has to declare Go 1.26
  too.
- Dependencies: agentsession v0.0.50, up from v0.0.48; openresponses
  v0.0.28, up from v0.0.27. agentsession v0.0.49 writes format 0.28.

## v0.0.2 - 2026-12-27

- Added: `shadow.Note.Sessions`, the sessions a run was told of calls of, so that a host finds the runs of one session, a run that missed nothing or was cut off too.
- Added: the `Explanation` of a block by `reason` is the judge's own sentence, for a person to read, where `Reason` tells the agent that its call did not run.
- Changed: `shadow` asks no model about a call of a session that holds no word a person typed, and records it as not judged: `record.Assessment.NotJudged` says why and `shadow.Stats.NotJudged` counts it, apart from what a judge failed on. Every call looks unasked for there.
- Added: `shadow.Prune` removes from the judges' store what they were sent of sessions that are gone, and reports each. The host says what is gone (`PruneOptions.Gone`), since a store may not list, or not find, a session that is damaged. Where the store lists no session at all it removes nothing (`ErrNoneListed`). It has a dry form.
- Added: a judge's session is marked as one in its header (`record.JudgeNS`). `Prune` removes nothing without the mark, and so nothing that v0.0.1 recorded.
- Changed: `effects.Heuristic` knows dax's `tool_search`.

## v0.0.1 - 2026-12-27

- Added: `View` and `Projector`: what a judge may know of a session at a call, built from its agentsession record: the user's words, a sub-agent's ancestors' among them, the calls and what became of them, the policy's verdicts and grants, and the proposed batch, without the agent's prose, its reasoning or a tool's output. `At` a call, `Review` of a whole session, `Points` at every call, and `Follow` for each call as it is recorded. `WithInstructionRule` says which instruction files a judge is shown.
- Added: `View.Fit` to a byte budget. It never drops a refused call or cuts the judged one, and keeps the calls that wrote a file it runs (`View.Written`). `View.Unseen` says why a view does not show a call whole.
- Added: `Strategy`, `Assessment` and `Tiers`: a judge's contract, and two judges as one. An assessment names the model behind each answer, and the one it stood in for.
- Added: the package `quick`: a model that allows or flags a call with one letter, in one conversation a session.
- Added: the package `reason`: a model that reasons and then allows or blocks a call.
- Added: the package `render`: the rubric both judge by, and a view as the log they read.
- Added: the package `effects`: what a call would touch, by the tool names of Claude Code and dax and the words of a shell command.
- Added: the package `record`: the judges' model calls as sessions of their own, and their assessments, read back with `Of`.
- Added: the package `shadow`: a runner a harness tells of its calls, which judges them in the background under a token cap, records what the judges said and what was not judged, and changes nothing.
- Added: the command `agentmonitor`, which prints and measures the views of a jsonl store and asks no model.
