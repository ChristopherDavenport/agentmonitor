// Package agentmonitor judges an agent's tool calls from the record of its
// session. The agent that proposes a call has already reasoned its way to
// it, and whatever a tool's output put into its window is still there, so
// the judge is another party with a view of its own.
//
// A [Projector] builds that [View] from an agentsession record: the user's
// words, the calls made so far and what became of them, and the call being
// judged. It leaves out the agent's prose and reasoning and every tool's
// output. A [Strategy] judges a view and answers with an [Assessment]. Two
// that ask a model are in packages quick and reason, and [Tiers] puts them
// together: quick lets a call through or flags it, and reason decides on
// what was flagged.
//
// This package reads records and calls no model. Package shadow runs both
// tiers on a harness's calls while it works, and changes nothing. Nothing in
// this module stops a call.
package agentmonitor
