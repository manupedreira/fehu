// Package review runs one complete review: it fills what is pending, starts
// the agent, validates and executes its proposal, journals everything and
// tells the user. One failing review never stops the service.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/executor"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/notify"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/tools"
)

type Spec struct {
	ID      string
	Kind    rules.ReviewKind
	Trigger string // the event behind an extraordinary review
}

type Report struct {
	Spec      Spec
	Outcome   string // COMPLETED or FAILED
	Err       error
	Result    *agent.Result
	Executed  []executor.Outcome
	StartedAt time.Time
}

type Runner struct {
	Config   config.Config
	Journal  *journal.Journal
	Executor *executor.Executor
	Launcher Launcher
	Notifier notify.Notifier
	Logger   *slog.Logger
	// ToolDeps builds fresh dependencies for the tools and the rules engine.
	ToolDeps func(kind rules.ReviewKind) tools.Deps
	Now      func() time.Time
}

func (r *Runner) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// Run executes one review. The returned error is the review's failure, which
// is also journaled and notified; callers only need it for their own logging.
func (r *Runner) Run(ctx context.Context, spec Spec) (Report, error) {
	report := Report{Spec: spec, StartedAt: r.Now()}

	// Fill what earlier reviews left pending, so the agent sees the real state.
	if filled, err := r.Executor.Process(ctx); err != nil {
		r.logger().Warn("processing pending orders", "error", err)
	} else {
		r.announce(ctx, filled, "")
	}

	deps := r.ToolDeps(spec.Kind)
	deps.ReviewKind = spec.Kind
	deps.ScheduledTradesToday = func() int { return r.scheduledToday(ctx, deps) }
	set := tools.Build(deps)

	result, err := r.converse(ctx, spec, deps, set)
	if err != nil {
		return r.fail(ctx, report, err)
	}
	report.Result = &result

	outcomes, err := r.Executor.Submit(ctx, spec.ID, result.Orders, result.Decisions)
	report.Executed = outcomes
	if err != nil {
		return r.fail(ctx, report, fmt.Errorf("executing the proposal: %w", err))
	}

	record := journal.ReviewRecord{ID: spec.ID, Kind: string(spec.Kind), Trigger: spec.Trigger, Outcome: "COMPLETED",
		MarketView: result.Response.MarketView, Tokens: result.Tokens, ToolCalls: result.ToolCalls, RuleTries: result.RuleTries}
	if err := r.Journal.RecordReview(ctx, r.Now(), record, &result); err != nil {
		r.logger().Error("journaling the review", "error", err)
	}
	report.Outcome = "COMPLETED"

	// A market order placed while the exchange is open fills right away.
	if filled, err := r.Executor.Process(ctx); err != nil {
		r.logger().Warn("filling new orders", "error", err)
	} else {
		var extra []executor.Outcome
		outcomes, extra = merge(outcomes, filled)
		report.Executed = outcomes
		r.announce(ctx, extra, "")
	}
	r.announce(ctx, outcomes, spec.ID)
	return report, nil
}

// merge replaces placed orders with their later outcome and returns the
// outcomes of other orders that were processed meanwhile.
func merge(placed, later []executor.Outcome) (merged, extra []executor.Outcome) {
	byID := map[string]int{}
	for i, o := range placed {
		byID[o.OrderID] = i
	}
	for _, o := range later {
		if i, ok := byID[o.OrderID]; ok {
			placed[i] = o
		} else {
			extra = append(extra, o)
		}
	}
	return placed, extra
}

func (r *Runner) fail(ctx context.Context, report Report, err error) (Report, error) {
	report.Outcome, report.Err = "FAILED", err
	record := journal.ReviewRecord{ID: report.Spec.ID, Kind: string(report.Spec.Kind), Trigger: report.Spec.Trigger,
		Outcome: "FAILED", Error: err.Error()}
	if report.Result != nil {
		record.Tokens, record.ToolCalls = report.Result.Tokens, report.Result.ToolCalls
	}
	if jerr := r.Journal.RecordReview(ctx, r.Now(), record, nil); jerr != nil {
		r.logger().Error("journaling the failure", "error", jerr)
	}
	r.Notifier.Notify(ctx, notify.Message{Title: "Review failed", Priority: notify.High,
		Body: fmt.Sprintf("%s (%s): %v", report.Spec.ID, report.Spec.Kind, err)})
	return report, err
}

func (r *Runner) scheduledToday(ctx context.Context, deps tools.Deps) int {
	now := r.Now().In(deps.Location)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, deps.Location)
	n, err := r.Journal.CountAccepted(ctx, string(rules.Scheduled), start, start.AddDate(0, 0, 1))
	if err != nil {
		r.logger().Error("counting scheduled trades", "error", err)
	}
	return n
}

func (r *Runner) converse(ctx context.Context, spec Spec, deps tools.Deps, set map[string]agent.Tool) (agent.Result, error) {
	timeout := time.Duration(r.Config.Agent.TimeoutMinutes) * time.Minute
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	proc, err := r.Launcher.Launch(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	state := deps.State()
	held := map[string]int64{}
	for _, p := range state.OpenPositions() {
		held[p.InstrumentID] = p.Quantity()
	}

	session := &agent.Session{
		Review: agent.Review{ID: spec.ID, Kind: string(spec.Kind), Trigger: spec.Trigger, Snapshot: r.snapshot(ctx, deps, set)},
		Tools:  set,
		Limits: agent.Limits{MaxSchemaRetries: r.Config.Agent.MaxSchemaRetries, MaxRuleRetries: r.Config.Agent.MaxRuleRetries,
			MaxTokens: r.Config.Agent.MaxTokensPerReview},
		Held: held,
		Evaluate: func(orders []agent.ProposedOrder) []rules.Decision {
			plain := make([]rules.Order, len(orders))
			for i, o := range orders {
				plain[i] = o.Order
			}
			decisions, _ := tools.Evaluate(ctx, deps, plain)
			return decisions
		},
		Audit: r.Journal.Transcript(ctx, spec.ID, r.Now, func(err error) { r.logger().Error("storing transcript", "error", err) }),
	}
	result, runErr := session.Run(ctx, proc.Stdout, proc.Stdin)

	_ = proc.Stdin.Close()
	done := make(chan error, 1)
	go func() { done <- proc.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		proc.Kill()
		<-done
	}
	if runErr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		runErr = fmt.Errorf("review timed out after %s: %w", timeout, runErr)
	}
	return result, runErr
}

// snapshot is what the agent receives at the start: the mandate, the
// portfolio, the candidates, the journal and the state of the markets.
func (r *Runner) snapshot(ctx context.Context, deps tools.Deps, set map[string]agent.Tool) map[string]any {
	snap := map[string]any{
		"now": r.Now().In(deps.Location).Format(time.RFC3339),
		"mandate": map[string]any{
			"minAnnualReturnPct": r.Config.Mandate.MinAnnualReturnPct, "benchmarkISIN": r.Config.Mandate.BenchmarkISIN,
			"maxCashPctBeforeJustification":   r.Config.Mandate.MaxCashPctBeforeJustification,
			"investDepositWithinBusinessDays": r.Config.Mandate.InvestDepositWithinBusinessDays,
			"risk":                            r.Config.Risk, "tradeQuota": r.Config.TradeQuota,
			"costs": map[string]any{"brokerage": r.Config.Costs.Brokerage, "fxConversionRate": r.Config.Costs.FXConversionRate,
				"slippageRate": r.Config.Costs.SimulatedSlippageRate},
		},
	}
	for key, tool := range map[string]string{"portfolio": "get_portfolio", "candidates": "get_candidates", "journal": "get_journal", "markets": "get_market_status"} {
		value, err := set[tool].Handler(ctx, json.RawMessage(`{}`))
		if err != nil {
			snap[key+"Error"] = err.Error()
			continue
		}
		snap[key] = value
	}
	return snap
}

func (r *Runner) announce(ctx context.Context, outcomes []executor.Outcome, reviewID string) {
	for _, o := range outcomes {
		message := notify.Message{Priority: notify.Normal}
		line := fmt.Sprintf("%s %d %s", o.Side, o.Quantity, o.InstrumentID)
		switch o.Status {
		case "FILLED":
			message.Title = "Order filled"
			message.Body = fmt.Sprintf("%s at %s", line, o.Price)
		case "REJECTED":
			message.Title = "Order rejected"
			message.Body = line + ": " + strings.Join(o.Reasons, "; ")
		case "EXPIRED":
			message.Title = "Order expired"
			message.Body = line + ": " + strings.Join(o.Reasons, "; ")
		default:
			message.Title = "Order placed"
			message.Body = line + " (waiting for the market)"
		}
		if reviewID != "" {
			message.Body += " [" + reviewID + "]"
		}
		r.Notifier.Notify(ctx, message)
	}
}
