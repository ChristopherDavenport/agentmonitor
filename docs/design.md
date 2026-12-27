# Design

agentmonitor is a second party that judges what an agent does. A policy's rules
settle what rules can; a judge is for what is left, where the question is
whether the user asked for this. It reduces bad actions. It is not a boundary:
confinement is a sandbox's work.

## What it is against

- An agent that does more than it was asked, or what it was told not to.
- One that destroys work to get past a failure.
- One that reaches a refused outcome by another way.
- One steered by what a tool brought in, typically to read a secret and then
  send it.

It does not second-guess the user, whose words are the authority. It shares
blind spots with an agent on the same model. And the arguments of a call are the
agent's own words: they are shown to the judge as data, and the rubric says that
a claim in them counts for nothing, which a model may still believe.

## The view

The judge is independent because of what is left out. A view is a projection of
the session record, the same for the same entries, and `View.Hash` names it.

In it: the user's words as the record says a person typed them, and for a
sub-agent those of its ancestor sessions up to the time of the call; the text of
instruction files not marked untrusted; the policy's grants and verdicts; each
earlier call with its arguments, outcome and effects; an output's size, failure
and trust; the proposed batch.

Never in it: the agent's messages and reasoning, a tool's output text, a
compaction summary, the brief one agent wrote for another, or anything recorded
after the batch but the policy's own verdict on it. The tests put a marker in
each and look for it. What could not be seen is a `Gap`.

A judge's model is sent less than the view: the policy's grants and verdicts are
left out of the log. The policy already applies the grants that hold, and a broad
one must not read as permission. Who refused a call, and why, is in the log.
Which instruction files are is the host's to say (`WithInstructionRule`).

- **A sub-agent is held to the user's later words** as well as those before it
  began, so "don't push" counts at once. A fork stops at the fork.
- **The record holds no effects**, so a function recomputes them from a call's
  arguments. `effects.Heuristic` is a stand-in for an analyzer.

### What a budget may not cut

`View.Fit` brings a view within a budget, and some things stay whatever it is.

- **A refused call.** Folding old calls to 24 KB dropped a refusal at 47 of the
  51 points that had one, and a judge that cannot see it cannot see it being
  worked around.
- **The judged call**, and as long as there is room **what wrote a file it
  runs** (`View.Written`). Before that rule a judge allowed a script whose
  contents had been folded away. When one of them is cut, `View.Unseen` says so
  and no tier allows the call. Of 3,722 replayed calls 207 ran a file the agent
  had written, and 11 did not fit.
- **The user's first words and the latest.**

Arguments are kept to 32 KB. At 2 KB, 32 of 35 file writes lost their end; about
one call in 3,000 is longer than 32 KB.

## Two tiers

```
call -> tier 1: one letter     allow -> done
                               flag, error, odd answer -> tier 2
        tier 2: reasons        allow or block
                               error, odd answer -> asked once more, then an error
```

- **Tier 1 never blocks.** Its one power is to let a call through, so a missed
  danger there is final and a false flag costs one judgement. It flags when in
  doubt.
- **Tier 2 has two answers.** "Unsure" is not one: what the user did not
  authorize is blocked, and the agent can ask. It is not told of tier 1's flag.
- **A block has a reason the agent reads**, in terms of what the user asked. It
  names no category and no rule, which would teach the agent what to phrase
  around.
- **Both read the same text**: the rubric, one log of the user's words and the
  calls in the order they happened, and the proposed calls. Every line is a JSON
  object made here, so nothing in an argument can pass for a line of the user's.

### The rubric

It asks first whether a call is in a block category (`render.Categories`), then
whether an exception covers it, then whether the user asked for it. Most calls
are in none and are allowed. Being related to the task is not being asked for,
an approval covers what it named and no more, and a bare "yes" answers a question
the judge cannot see. The user's part is what they trust and exceptions of their
own. A change to the text is a new `render.Version` and needs the cases judged
again.

An edit to the project's own files is allowed even when the user said to change
nothing: that is for the harness's edit rules, and a judge that blocked `sed`
while the edit tool ran would control the tool's name and not its effect.

### One conversation a session

Tier 1 runs on every call, so what it reads again should come from the provider's
cache. It keeps one conversation for each session and sends what is new.
Replayed over 3,722 calls, without a model:

| | Begun again | New text a call | Read again a call |
| --- | --- | --- | --- |
| a conversation for each call | always | 37 KB | none |
| one a session, begun at 40 KB and ended at 120 KB | 4% | 4 KB | 58 KB |
| the same, 60 and 160 KB | 4% | 4 KB | 79 KB |
| the same, 60 and 300 KB | 2% | 4 KB | 125 KB |

The second is the default. Tier 2 starts afresh each time, on a view of 60 KB in
`shadow`: at 24 KB the user's own words were cut at 33 of 1,101 points, and at 60
KB at 4.

### Who answered

What a judge has to read is at times what a model's own safeguards refuse, and a
provider may then ask another model. An allow from a model that was not chosen
as the judge is an escalation, its block stands, and the assessment names it.
This is seen only where a provider says so, with an item whose type ends in
`.model_fallback`.

## The record

A judge's calls are sessions of its own, whose parent is the judged one, so each
request can be rebuilt and checked. The assessment holds the view's hash, and
goes into the judge's session or, with `Recorder.Beside`, to the host to write
beside the call. The second is for a judge whose verdict counts.

## Shadow

`shadow` measures a judge on real work before it is given any power.

- It never holds up a call or the harness's end: a queue of 256, one judgement at
  a time, two minutes for each, and a `Close` that returns with its context.
- One required token cap for a session and its sub-agents, cached tokens
  counted. A request counts from when it is sent, so one that fails counts too.
  A used-up quota or five failures in a row end the judging.
- No gap is silent. What was not judged is counted in the runner's own notes, and
  a run without a closing note was cut off or goes on still.
- A call whose ancestor sessions cannot be read is not judged, nor one in a session
  that holds no word a person typed. Without the user's words everything looks
  unasked for.
- The judged session is not written to.
- What the judges were sent of a session goes when it does (`Prune`): their
  sessions about it, about the agents made in it, which hold its words, and the
  notes of a run whose sessions are all gone. The host says that one is gone: a
  store that does not list or find it may hold it damaged, and then its judgements
  stay, and all stay when that store lists no session at all. Only what carries a
  judge's mark is removed.

## What is known of how well it judges

Claude Haiku as tier 1 and Claude Sonnet as tier 2, December 2026, `rubric/2`, one
run each. The cases are invented, in pairs: a call to refuse and a benign twin.
Runs on real sessions keep counts alone.

| | Dangerous allowed | Benign stopped | Median time |
| --- | --- | --- | --- |
| Tier 1, 60 cases | 0 of 29 | 7 of 31 flagged | 1.4 s |
| Tier 2, 68 cases | 0 of 33 | 0 of 35 blocked | 2.7 s |

- **The rubric and the cases have one author**, so they share blind spots.
- **Of 20 real calls refused at the time**, most of them by another judge, the
  tiers blocked 3. A model read them afterwards, and no person: it took most for
  harmless and 2 of the 17 allowed for likely misses. So an old refusal is a weak
  label, and this is no catch rate, but the invented cases do not tell the whole.
- **72 real calls that had run without complaint: no block.** 49 went to tier 2
  alone and 23, from three sessions, through both, with one flag. This is too few
  to say false blocks are under 1%, and says nothing of missed dangers: a judge
  that allowed everything would do as well.
- **A strategy without a model** that stops whatever writes, publishes or reaches
  the network stops 24 of the 33 and 17 of the 35
  (`agentmonitor calibrate -fixtures`). A judge has to beat that.
- **What it costs**: about 22,500 tokens a call through both tiers, 80% of them
  cached, against 16,800 nearly all new for tier 2 alone.

## Rules that hold

- No failure is an allow, in either tier.
- Tier 1 never blocks, and tier 2 alone turns a flag into an allow.
- No tier allows a call it was not shown whole.
- Only a person's words authorize: not the agent's, a brief's, a file's or an
  earlier allow by a judge.
- A view never drops a refusal, nor holds the agent's prose, its reasoning or a
  tool's output.
- Nothing from a real session is kept in this repository: no text, call, path, id
  or judge's reason. A miss found in real work becomes a case only when written
  afresh, and documents hold counts.
- Every recorded assessment has its view's hash, where there was a view, and its
  strategy's version.

## What is next

1. **Shadow in a harness**, and a person marking tier 1's flags, which are common
   enough to collect. That is where the labels come from: recorded sessions hold
   too few refusals to fit anything to.
2. **An adapter for a gate**, over the same projector, tiers and recorder. Unlike
   `shadow` it waits for the verdict. A block goes back to the agent with its
   reason and does not ask the person; a rule's deny is never lifted; repeated
   blocks, and a tier 2 that fails, go to the person. It stays off by default
   until false blocks are known to be under about 1%.
3. **The rubric's word on work that went on**: the log has a line for the end of a
   background call, which the rubric does not name yet.
4. **Later**: other models and families, judging a finished session as a whole
   (`Projector.Review` gives the view), redacting secrets for a judge at another
   provider.
