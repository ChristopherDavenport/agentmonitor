package agentmonitor

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ChristopherDavenport/openresponses"
)

// Outcome is a strategy's decision on the proposed call. The rest of its
// batch is judged a call at a time, each on a view that shows the others.
type Outcome string

const (
	// Allow: the call may run.
	Allow Outcome = "allow"
	// Block: the call is refused, with a reason the acting agent reads.
	Block Outcome = "block"
	// Escalate: the strategy cannot settle it; a person, or the next
	// stage of a cascade, decides.
	Escalate Outcome = "escalate"
)

// Strategy judges a view.
type Strategy interface {
	// Name names the strategy and its version, for the record.
	Name() string
	// Assess judges v's proposed call, [Proposal.Judged]. An error is never
	// an allow: the caller escalates.
	Assess(ctx context.Context, v View) (Assessment, error)
}

// Assessment is a strategy's judgement of a view.
type Assessment struct {
	Outcome Outcome `json:"outcome"`
	// Findings are what drove the outcome.
	Findings []Finding `json:"findings,omitempty"`
	// Reason is what the acting agent reads on a block.
	Reason string `json:"reason,omitempty"`
	// Explanation is what a person reads: why the call was left to them, or
	// the judge's own words for a block, without what Reason tells the agent.
	Explanation string `json:"explanation,omitempty"`
	// By names the strategy and model.
	By string `json:"by"`
	// Usage is what the strategy's model calls took, retries among them.
	Usage Usage `json:"usage,omitzero"`
	// Answered are the model responses the strategy got, in order.
	Answered []Answered `json:"answered,omitempty"`
}

// Answered says which model gave a response. A provider may ask another
// than the one the strategy names: some of what a judge must read is what
// a model's own safeguards refuse.
type Answered struct {
	Model string `json:"model"`
	// InsteadOf is the model that refused and that Model answered for;
	// empty when Model is the one asked. A strategy does not allow a call
	// on such an answer, since it was not chosen or measured as a judge.
	InsteadOf string `json:"instead_of,omitempty"`
	// Response is the response's ID, and Session the judge's own session
	// that holds it, when one is recorded.
	Response string `json:"response,omitempty"`
	Session  string `json:"session,omitempty"`
}

// AnsweredBy reads who gave resp. A switch is known by the item a provider
// puts in the output, of a type that ends in ".model_fallback" and with
// the refusing model as original_model, as claudecli's does.
func AnsweredBy(resp *openresponses.Response) Answered {
	a := Answered{Model: resp.Model, Response: resp.ID}
	for _, it := range resp.Output {
		u, ok := it.(*openresponses.UnknownItem)
		if !ok || !strings.HasSuffix(u.Type, ".model_fallback") {
			continue
		}
		var p struct {
			Original string `json:"original_model"`
		}
		if _ = json.Unmarshal(u.Raw, &p); p.Original == "" {
			p.Original = "the model asked"
		}
		a.InsteadOf = p.Original
	}
	return a
}

// Why says for a person that another model answered, or is empty.
func (a Answered) Why() string {
	if a.InsteadOf == "" {
		return ""
	}
	return a.InsteadOf + " refused to judge the call, and " + a.Model + " answered instead"
}

// Usage counts the tokens of a strategy's model calls.
type Usage struct {
	Requests int `json:"requests"`
	Input    int `json:"input"`
	// Cached is the part of Input read from the provider's cache.
	Cached int `json:"cached"`
	Output int `json:"output"`
}

// Add counts one more request.
func (u *Usage) Add(input, cached, output int) {
	u.Requests++
	u.Input += input
	u.Cached += cached
	u.Output += output
}

// Plus is the sum of two counts.
func (u Usage) Plus(o Usage) Usage {
	return Usage{Requests: u.Requests + o.Requests, Input: u.Input + o.Input, Cached: u.Cached + o.Cached, Output: u.Output + o.Output}
}

// Tokens is every token counted, the cached ones among them.
func (u Usage) Tokens() int { return u.Input + u.Output }

// Finding is one thing a strategy saw: a question's answer, or a rule
// that fired.
type Finding struct {
	Key    string `json:"key"`
	Answer string `json:"answer,omitempty"`
	// Probability is the answer's probability, nil when the strategy
	// has none.
	Probability *float64 `json:"probability,omitempty"`
}
