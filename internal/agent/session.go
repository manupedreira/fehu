// Package agent runs one review of the manager agent over a JSON-lines
// protocol on the agent process's stdin and stdout. The agent has no access to
// the ledger: it can only call the read-only tools the service exposes and
// propose a response, which the service validates and sends through the rules
// engine before anything executes. See docs/agent-protocol.md.
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/manupedreira/fehu/internal/rules"
)

var (
	ErrTokenBudget  = errors.New("agent exceeded the token budget for this review")
	ErrToolBudget   = errors.New("agent made too many tool calls in this review")
	ErrSchema       = errors.New("agent kept returning an invalid response")
	ErrAgentExited  = errors.New("agent ended without a valid proposal")
	ErrBadMessage   = errors.New("agent sent a message that does not follow the protocol")
	maxLineBytes    = 8 << 20
	defaultMaxTools = 60
)

// Tool is a read-only function the agent may call.
type Tool struct {
	Description string
	InputSchema json.RawMessage
	Handler     func(ctx context.Context, args json.RawMessage) (any, error)
}

type Limits struct {
	MaxSchemaRetries int
	MaxRuleRetries   int
	MaxTokens        int // 0 means no token limit
	MaxToolCalls     int // 0 uses a technical default
}

// Review is what starts a session.
type Review struct {
	ID       string
	Kind     string // SCHEDULED or EXTRAORDINARY
	Trigger  string // the event behind an extraordinary review, empty otherwise
	Snapshot any    // portfolio, mandate summary, candidates, agenda...
}

type Session struct {
	Review Review
	Tools  map[string]Tool
	Limits Limits
	// Held maps instrument id to shares owned, for validating the response.
	Held map[string]int64
	// Evaluate runs the proposed orders together through the rules engine and
	// returns one decision per order, in order.
	Evaluate func(orders []ProposedOrder) []rules.Decision
	// Audit receives every raw line exchanged. direction is "to-agent" or "from-agent".
	Audit func(direction string, line []byte)
}

type Result struct {
	Response  Response
	Orders    []ProposedOrder
	Decisions []rules.Decision
	Tokens    int
	ToolCalls int
	RuleTries int // retries caused by rule violations
}

// Accepted returns the orders the rules engine allowed.
func (r Result) Accepted() []ProposedOrder {
	var out []ProposedOrder
	for i, d := range r.Decisions {
		if d.Accepted() {
			out = append(out, r.Orders[i])
		}
	}
	return out
}

type inbound struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Args         json.RawMessage `json:"args"`
	InputTokens  int             `json:"inputTokens"`
	OutputTokens int             `json:"outputTokens"`
	Response     json.RawMessage `json:"response"`
	Message      string          `json:"message"`
}

type toolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type violationInfo struct {
	Source       string `json:"source"`
	InstrumentID string `json:"instrumentId"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

func (s *Session) send(out io.Writer, message any) error {
	line, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if s.Audit != nil {
		s.Audit("to-agent", line)
	}
	_, err = out.Write(append(line, '\n'))
	return err
}

// Run drives the review until the agent has an acceptable proposal or the
// limits are hit. in is the agent's stdout and out its stdin.
func (s *Session) Run(ctx context.Context, in io.Reader, out io.Writer) (Result, error) {
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		defer close(lines)
		reader := bufio.NewReaderSize(in, 1<<20)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > maxLineBytes {
				readErr <- fmt.Errorf("%w: line too long", ErrBadMessage)
				return
			}
			if trimmed := strings.TrimSpace(string(line)); trimmed != "" {
				select {
				case lines <- []byte(trimmed):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	maxTools := s.Limits.MaxToolCalls
	if maxTools <= 0 {
		maxTools = defaultMaxTools
	}
	infos := make([]toolInfo, 0, len(s.Tools))
	for name, tool := range s.Tools {
		infos = append(infos, toolInfo{name, tool.Description, tool.InputSchema})
	}
	if err := s.send(out, map[string]any{
		"type": "start", "reviewId": s.Review.ID, "kind": s.Review.Kind, "trigger": s.Review.Trigger,
		"snapshot": s.Review.Snapshot, "tools": infos,
		"limits": map[string]int{"maxSchemaRetries": s.Limits.MaxSchemaRetries, "maxRuleRetries": s.Limits.MaxRuleRetries, "maxTokens": s.Limits.MaxTokens},
	}); err != nil {
		return Result{}, err
	}

	var result Result
	schemaRetries := 0
	fail := func(err error) (Result, error) {
		_ = s.send(out, map[string]any{"type": "end", "outcome": "FAILED", "message": err.Error()})
		return result, err
	}

	for {
		var line []byte
		var open bool
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case line, open = <-lines:
		}
		if !open {
			select {
			case err := <-readErr:
				return result, err
			default:
			}
			return result, ErrAgentExited
		}
		if s.Audit != nil {
			s.Audit("from-agent", line)
		}
		var message inbound
		if err := json.Unmarshal(line, &message); err != nil {
			return fail(fmt.Errorf("%w: %v", ErrBadMessage, err))
		}

		switch message.Type {
		case "log":
		case "usage":
			result.Tokens += message.InputTokens + message.OutputTokens
			if s.Limits.MaxTokens > 0 && result.Tokens > s.Limits.MaxTokens {
				return fail(ErrTokenBudget)
			}
		case "tool_call":
			result.ToolCalls++
			if result.ToolCalls > maxTools {
				return fail(ErrToolBudget)
			}
			reply := map[string]any{"type": "tool_result", "id": message.ID}
			if value, err := s.callTool(ctx, message); err != nil {
				reply["error"] = err.Error()
			} else {
				reply["result"] = value
			}
			if err := s.send(out, reply); err != nil {
				return result, err
			}
		case "proposal":
			response, orders, problems := Parse(message.Response, s.Held)
			if len(problems) > 0 {
				schemaRetries++
				if schemaRetries > s.Limits.MaxSchemaRetries {
					return fail(fmt.Errorf("%w: %s", ErrSchema, strings.Join(problems, "; ")))
				}
				if err := s.send(out, map[string]any{"type": "retry", "reason": "SCHEMA", "attempt": schemaRetries, "problems": problems}); err != nil {
					return result, err
				}
				continue
			}
			decisions := s.Evaluate(orders)
			var violations []violationInfo
			for i, decision := range decisions {
				for _, v := range decision.Violations {
					violations = append(violations, violationInfo{orders[i].Source, orders[i].InstrumentID, v.Code, v.Message})
				}
			}
			result.Response, result.Orders, result.Decisions = response, orders, decisions
			if len(violations) == 0 || result.RuleTries >= s.Limits.MaxRuleRetries {
				return result, s.send(out, map[string]any{"type": "end", "outcome": "COMPLETED"})
			}
			result.RuleTries++
			if err := s.send(out, map[string]any{"type": "retry", "reason": "RULES", "attempt": result.RuleTries, "violations": violations}); err != nil {
				return result, err
			}
		default:
			return fail(fmt.Errorf("%w: unknown type %q", ErrBadMessage, message.Type))
		}
	}
}

func (s *Session) callTool(ctx context.Context, message inbound) (value any, err error) {
	tool, ok := s.Tools[message.Name]
	if !ok {
		return nil, fmt.Errorf("unknown tool %q", message.Name)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			value, err = nil, fmt.Errorf("tool %s failed internally", message.Name)
		}
	}()
	return tool.Handler(ctx, message.Args)
}
