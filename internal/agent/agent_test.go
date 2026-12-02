package agent_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/rules"
)

var held = map[string]int64{"SAN.MC": 100, "ITX.MC": 50}

func response(extra string) string {
	return `{"marketView":"calm","positionReviews":[
	 {"instrumentId":"SAN.MC","action":"HOLD","rationale":"thesis intact","thesisStillValid":true},
	 {"instrumentId":"ITX.MC","action":"HOLD","rationale":"thesis intact","thesisStillValid":true}],
	 "newOrders":[` + extra + `],"cashDecision":{"action":"HOLD_CASH","rationale":"nothing compelling"}}`
}

const buy = `{"instrumentId":"IBE.MC","side":"BUY","quantity":10,"orderType":"MARKET","thesis":"t","horizon":"1y","confidence":0.6,"invalidation":"i"}`

func TestParseAcceptsAValidResponse(t *testing.T) {
	r, orders, problems := agent.Parse([]byte(response("")), held)
	if len(problems) != 0 || len(orders) != 0 || r.MarketView != "calm" {
		t.Fatalf("problems=%v orders=%v", problems, orders)
	}
	_, orders, problems = agent.Parse([]byte(strings.Replace(response(buy), `"HOLD_CASH"`, `"INVEST"`, 1)), held)
	if len(problems) != 0 || len(orders) != 1 || orders[0].Source != "newOrders[0]" || orders[0].Quantity != 10 {
		t.Fatalf("problems=%v orders=%+v", problems, orders)
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	cases := map[string]string{
		"missing position":    `{"marketView":"m","positionReviews":[{"instrumentId":"SAN.MC","action":"HOLD","rationale":"r","thesisStillValid":true}],"newOrders":[],"cashDecision":{"action":"HOLD_CASH","rationale":"r"}}`,
		"unknown field":       `{"marketView":"m","extra":1}`,
		"not json":            `hello`,
		"limit no price":      response(`{"instrumentId":"IBE.MC","side":"BUY","quantity":1,"orderType":"LIMIT","thesis":"t","horizon":"h","confidence":0.5,"invalidation":"i"}`),
		"buy without thesis":  response(`{"instrumentId":"IBE.MC","side":"BUY","quantity":1,"orderType":"MARKET","thesis":"","horizon":"h","confidence":0.5,"invalidation":"i"}`),
		"confidence range":    response(strings.Replace(buy, "0.6", "1.5", 1)),
		"sell more than held": response(`{"instrumentId":"SAN.MC","side":"SELL","quantity":500,"orderType":"MARKET","thesis":"t","horizon":"h","confidence":0.5,"invalidation":"i"}`),
		"invest without buy":  strings.Replace(response(""), `"HOLD_CASH"`, `"INVEST"`, 1),
		"reduce too much":     strings.Replace(response(""), `"action":"HOLD","rationale":"thesis intact","thesisStillValid":true},`, `"action":"REDUCE","quantity":100,"rationale":"r","thesisStillValid":true},`, 1),
		"conflicting sale":    response(`{"instrumentId":"SAN.MC","side":"SELL","quantity":5,"orderType":"MARKET","thesis":"t","horizon":"h","confidence":0.5,"invalidation":"i"}`),
	}
	for name, raw := range cases {
		if name == "conflicting sale" {
			raw = strings.Replace(raw, `"action":"HOLD","rationale":"thesis intact","thesisStillValid":true},`, `"action":"SELL","rationale":"r","thesisStillValid":false},`, 1)
		}
		if _, _, problems := agent.Parse([]byte(raw), held); len(problems) == 0 {
			t.Errorf("%s: expected problems", name)
		}
	}
}

func TestParseSellAndReduceBecomeOrders(t *testing.T) {
	raw := strings.NewReplacer(
		`{"instrumentId":"SAN.MC","action":"HOLD","rationale":"thesis intact","thesisStillValid":true}`,
		`{"instrumentId":"SAN.MC","action":"SELL","rationale":"thesis broken","thesisStillValid":false}`,
		`{"instrumentId":"ITX.MC","action":"HOLD","rationale":"thesis intact","thesisStillValid":true}`,
		`{"instrumentId":"ITX.MC","action":"REDUCE","quantity":20,"rationale":"trim","thesisStillValid":true}`,
	).Replace(response(""))
	_, orders, problems := agent.Parse([]byte(raw), held)
	if len(problems) != 0 || len(orders) != 2 || orders[0].Quantity != 100 || orders[1].Quantity != 20 {
		t.Fatalf("problems=%v orders=%+v", problems, orders)
	}
}

// fakeAgent speaks the protocol from the other side of two pipes.
type fakeAgent struct {
	script func(send func(string), receive func() map[string]any)
}

func run(t *testing.T, s *agent.Session, fake fakeAgent) (agent.Result, error) {
	t.Helper()
	agentOutR, agentOutW := io.Pipe() // agent stdout -> service
	agentInR, agentInW := io.Pipe()   // service -> agent stdin
	go func() {
		defer agentOutW.Close()
		scanner := bufio.NewScanner(agentInR)
		scanner.Buffer(make([]byte, 1<<20), 8<<20)
		send := func(line string) { fmt.Fprintln(agentOutW, line) }
		receive := func() map[string]any {
			if !scanner.Scan() {
				return nil
			}
			var m map[string]any
			json.Unmarshal(scanner.Bytes(), &m)
			return m
		}
		fake.script(send, receive)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := s.Run(ctx, agentOutR, agentInW)
	agentInW.Close()
	return result, err
}

func proposal(raw string) string {
	encoded, _ := json.Marshal(json.RawMessage(raw))
	return `{"type":"proposal","response":` + string(encoded) + `}`
}

func baseSession(evaluate func([]agent.ProposedOrder) []rules.Decision) *agent.Session {
	return &agent.Session{
		Review: agent.Review{ID: "r1", Kind: "SCHEDULED", Snapshot: map[string]any{"cash": 1000}},
		Tools: map[string]agent.Tool{
			"quote": {Description: "latest quote", Handler: func(_ context.Context, args json.RawMessage) (any, error) {
				return map[string]any{"price": 12.5}, nil
			}},
			"boom": {Handler: func(context.Context, json.RawMessage) (any, error) { panic("bug") }},
		},
		Limits:   agent.Limits{MaxSchemaRetries: 1, MaxRuleRetries: 1, MaxTokens: 1000, MaxToolCalls: 3},
		Held:     held,
		Evaluate: evaluate,
	}
}

func accept(orders []agent.ProposedOrder) []rules.Decision {
	out := make([]rules.Decision, len(orders))
	for i, o := range orders {
		out[i] = rules.Decision{Order: o.Order}
	}
	return out
}

func TestSessionToolsThenProposal(t *testing.T) {
	var audited int
	s := baseSession(accept)
	s.Audit = func(string, []byte) { audited++ }
	result, err := run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		start := receive()
		if start["type"] != "start" || start["reviewId"] != "r1" {
			t.Errorf("bad start: %v", start)
		}
		send(`{"type":"tool_call","id":"1","name":"quote","args":{"id":"SAN.MC"}}`)
		if reply := receive(); reply["id"] != "1" || reply["result"] == nil {
			t.Errorf("tool reply: %v", reply)
		}
		send(`{"type":"tool_call","id":"2","name":"nope","args":{}}`)
		if reply := receive(); reply["error"] == nil {
			t.Errorf("unknown tool should error: %v", reply)
		}
		send(`{"type":"tool_call","id":"3","name":"boom","args":{}}`)
		if reply := receive(); reply["error"] == nil {
			t.Errorf("panic should become an error: %v", reply)
		}
		send(`{"type":"usage","inputTokens":100,"outputTokens":50}`)
		send(proposal(response("")))
		if end := receive(); end["type"] != "end" || end["outcome"] != "COMPLETED" {
			t.Errorf("end: %v", end)
		}
	}})
	if err != nil || result.Tokens != 150 || result.ToolCalls != 3 || audited == 0 {
		t.Fatalf("result=%+v err=%v audited=%d", result, err, audited)
	}
}

func TestSessionSchemaRetryThenFailure(t *testing.T) {
	s := baseSession(accept)
	_, err := run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		send(proposal(`{"marketView":""}`))
		if retry := receive(); retry["type"] != "retry" || retry["reason"] != "SCHEMA" {
			t.Errorf("retry: %v", retry)
		}
		send(proposal(`{"marketView":""}`))
		if end := receive(); end["outcome"] != "FAILED" {
			t.Errorf("end: %v", end)
		}
	}})
	if !errors.Is(err, agent.ErrSchema) {
		t.Fatalf("want ErrSchema, got %v", err)
	}
}

func TestSessionRuleViolationsAreReturnedOnce(t *testing.T) {
	calls := 0
	evaluate := func(orders []agent.ProposedOrder) []rules.Decision {
		calls++
		out := accept(orders)
		if calls == 1 {
			out[0].Violations = []rules.Violation{{Code: rules.CodePositionLimit, Message: "too big"}}
		}
		return out
	}
	s := baseSession(evaluate)
	withBuy := strings.Replace(response(buy), `"HOLD_CASH"`, `"INVEST"`, 1)
	result, err := run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		send(proposal(withBuy))
		retry := receive()
		violations, _ := retry["violations"].([]any)
		if retry["reason"] != "RULES" || len(violations) != 1 {
			t.Errorf("retry: %v", retry)
		}
		send(proposal(withBuy))
		receive() // end
	}})
	if err != nil || result.RuleTries != 1 || len(result.Accepted()) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestSessionKeepsRejectionsAfterLastRetry(t *testing.T) {
	evaluate := func(orders []agent.ProposedOrder) []rules.Decision {
		out := accept(orders)
		out[0].Violations = []rules.Violation{{Code: rules.CodeSectorLimit, Message: "no"}}
		return out
	}
	s := baseSession(evaluate)
	s.Limits.MaxRuleRetries = 0
	withBuy := strings.Replace(response(buy), `"HOLD_CASH"`, `"INVEST"`, 1)
	result, err := run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		send(proposal(withBuy))
		receive()
	}})
	if err != nil || len(result.Accepted()) != 0 || len(result.Decisions) != 1 || result.Decisions[0].Accepted() {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestSessionBudgetsAndBrokenAgents(t *testing.T) {
	s := baseSession(accept)
	_, err := run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		send(`{"type":"usage","inputTokens":900,"outputTokens":900}`)
		receive()
	}})
	if !errors.Is(err, agent.ErrTokenBudget) {
		t.Errorf("tokens: %v", err)
	}

	s = baseSession(accept)
	_, err = run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		for i := 0; i < 5; i++ {
			send(`{"type":"tool_call","id":"x","name":"quote","args":{}}`)
			if receive()["type"] == "end" {
				return
			}
		}
	}})
	if !errors.Is(err, agent.ErrToolBudget) {
		t.Errorf("tools: %v", err)
	}

	s = baseSession(accept)
	_, err = run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) { receive() }})
	if !errors.Is(err, agent.ErrAgentExited) {
		t.Errorf("exit: %v", err)
	}

	s = baseSession(accept)
	_, err = run(t, s, fakeAgent{func(send func(string), receive func() map[string]any) {
		receive()
		send(`garbage`)
		receive()
	}})
	if !errors.Is(err, agent.ErrBadMessage) {
		t.Errorf("garbage: %v", err)
	}
}
