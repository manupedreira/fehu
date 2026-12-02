package review_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/executor"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/notify"
	"github.com/manupedreira/fehu/internal/review"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/screen"
	"github.com/manupedreira/fehu/internal/tools"
	"github.com/manupedreira/fehu/internal/universe"
)

var madrid, _ = time.LoadLocation("Europe/Madrid")
var t0 = time.Date(2027, 1, 12, 8, 30, 0, 0, madrid)

type market struct{ data.MarketDataProvider }

func (market) Quote(_ context.Context, id string) (data.Quote, error) {
	return data.Quote{InstrumentID: id, Price: decimal.NewFromInt(10), At: t0, Currency: "EUR"}, nil
}
func (market) History(context.Context, string, time.Time, time.Time) ([]data.Bar, error) {
	return nil, data.ErrNotFound
}
func (market) Dividends(context.Context, string, time.Time, time.Time) ([]data.Dividend, error) {
	return nil, nil
}
func (market) EarningsCalendar(context.Context, []string, time.Time, time.Time) ([]data.Earnings, error) {
	return nil, data.ErrUnsupported
}

type calendar struct{ open bool }

func (c calendar) IsOpen(string, time.Time) bool             { return c.open }
func (c calendar) NextOpen(_ string, at time.Time) time.Time { return at.Add(time.Hour) }

type rig struct {
	runner   *review.Runner
	ledger   *ledger.Ledger
	journal  *journal.Journal
	notifier *notify.Recorder
}

func newRig(t *testing.T, launcher review.Launcher, open bool) *rig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.Open(ctx, filepath.Join(dir, "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(); j.Close() })
	if _, err := l.Append(ctx, t0.Add(-24*time.Hour), "manager", ledger.Deposit{AmountEUR: decimal.NewFromInt(10000)}); err != nil {
		t.Fatal(err)
	}

	cfg := configtest.Standard()
	cfg.Agent.MaxRuleRetries, cfg.Agent.MaxSchemaRetries = 1, 1
	inst := universe.Instrument{ID: "IBE.MC", ISIN: "I", Exchange: "MC", Currency: "EUR", Country: "ES", Sector: "Utilities", Type: universe.Stock, RiskClass: 3}
	instrument := func(_ context.Context, id string) (universe.Instrument, error) {
		if id != inst.ID {
			return universe.Instrument{}, data.ErrNotFound
		}
		return inst, nil
	}
	now := func() time.Time { return t0 }
	cal := calendar{open: open}
	ex := &executor.Executor{Ledger: l, Portfolio: "manager", Market: market{}, Calendar: cal, Instrument: instrument, Config: cfg, Now: now}
	rec := &notify.Recorder{}
	runner := &review.Runner{
		Config: cfg, Journal: j, Executor: ex, Launcher: launcher, Notifier: rec, Now: now,
		ToolDeps: func(kind rules.ReviewKind) tools.Deps {
			return tools.Deps{
				Config: cfg, Market: market{}, Calendar: cal, Journal: j,
				State:      func() *ledger.State { return l.State("manager") },
				Instrument: instrument, Candidates: func() []screen.Metrics { return nil },
				Engine: rules.New(cfg), Filter: configtest.StandardFilter(), Location: madrid, ReviewKind: kind, Now: now,
				BenchmarkCountryWeightsPct: map[string]float64{"ES": 5},
			}
		},
	}
	return &rig{runner, l, j, rec}
}

// pipeLauncher runs a scripted agent in a goroutine.
type pipeLauncher struct {
	script func(send func(string), receive func() map[string]any)
}

func (p pipeLauncher) Launch(context.Context) (review.Process, error) {
	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		scanner := bufio.NewScanner(inR)
		scanner.Buffer(make([]byte, 1<<20), 8<<20)
		receive := func() map[string]any {
			if !scanner.Scan() {
				return nil
			}
			var m map[string]any
			json.Unmarshal(scanner.Bytes(), &m)
			return m
		}
		p.script(func(line string) { fmt.Fprintln(outW, line) }, receive)
		done <- nil
	}()
	return review.Process{Stdin: inW, Stdout: outR, Wait: func() error { return <-done }, Kill: func() {}}, nil
}

func proposal(raw string) string {
	encoded, _ := json.Marshal(json.RawMessage(raw))
	return `{"type":"proposal","response":` + string(encoded) + `}`
}

const buyResponse = `{"marketView":"calm","positionReviews":[],"newOrders":[{"instrumentId":"IBE.MC","side":"BUY","quantity":%d,
	"orderType":"MARKET","thesis":"steady dividends","horizon":"1y","confidence":0.7,"invalidation":"payout cut"}],
	"cashDecision":{"action":"INVEST","rationale":"deposit"}}`

func TestReviewEndToEndFillsAndJournals(t *testing.T) {
	var sawStart map[string]any
	launcher := pipeLauncher{func(send func(string), receive func() map[string]any) {
		sawStart = receive()
		send(`{"type":"tool_call","id":"1","name":"check_orders","args":{"orders":[{"instrumentId":"IBE.MC","side":"BUY","quantity":50}]}}`)
		receive()
		send(`{"type":"usage","inputTokens":1000,"outputTokens":200}`)
		send(proposal(fmt.Sprintf(buyResponse, 50)))
		receive() // end
	}}
	r := newRig(t, launcher, true)
	report, err := r.runner.Run(context.Background(), review.Spec{ID: "S-2027-01-12-0830", Kind: rules.Scheduled})
	if err != nil || report.Outcome != "COMPLETED" {
		t.Fatalf("report=%+v err=%v", report, err)
	}

	if _, ok := sawStart["snapshot"].(map[string]any)["portfolio"]; !ok || len(sawStart["tools"].([]any)) != 10 {
		t.Errorf("start message incomplete: %v", sawStart)
	}
	state := r.ledger.State("manager")
	if state.Positions["IBE.MC"] == nil || state.Positions["IBE.MC"].Quantity() != 50 || state.PendingCount() != 0 {
		t.Fatalf("the order should be filled: %+v", state.Positions)
	}
	theses, _ := r.journal.OpenTheses(context.Background())
	if len(theses) != 1 || theses[0].Invalidation != "payout cut" {
		t.Errorf("theses: %+v", theses)
	}
	recent, _ := r.journal.Recent(context.Background(), 1)
	if recent[0].Review.Tokens != 1200 || recent[0].Review.ToolCalls != 1 {
		t.Errorf("review record: %+v", recent[0].Review)
	}
	lines, _ := r.journal.TranscriptOf(context.Background(), "S-2027-01-12-0830")
	if len(lines) < 5 {
		t.Errorf("transcript has %d lines", len(lines))
	}
	if n, _ := r.journal.CountAccepted(context.Background(), "SCHEDULED", t0.Add(-time.Hour), t0.Add(time.Hour)); n != 1 {
		t.Errorf("scheduled count %d", n)
	}
	msgs := r.notifier.All()
	if len(msgs) != 1 || msgs[0].Title != "Order filled" {
		t.Errorf("notifications: %+v", msgs)
	}
}

func TestReviewWithClosedMarketLeavesTheOrderPending(t *testing.T) {
	launcher := pipeLauncher{func(send func(string), receive func() map[string]any) {
		receive()
		send(proposal(fmt.Sprintf(buyResponse, 50)))
		receive()
	}}
	r := newRig(t, launcher, false)
	if _, err := r.runner.Run(context.Background(), review.Spec{ID: "S-1", Kind: rules.Scheduled}); err != nil {
		t.Fatal(err)
	}
	if state := r.ledger.State("manager"); state.PendingCount() != 1 || len(state.Positions) != 0 {
		t.Fatalf("expected one pending order: %+v", state)
	}
	if msgs := r.notifier.All(); len(msgs) != 1 || msgs[0].Title != "Order placed" {
		t.Errorf("notifications: %+v", msgs)
	}
}

func TestRuleViolationIsSentBackAndFixed(t *testing.T) {
	var retry map[string]any
	launcher := pipeLauncher{func(send func(string), receive func() map[string]any) {
		receive()
		send(proposal(fmt.Sprintf(buyResponse, 5000))) // 50,000 EUR: far beyond the position limit and the cash
		retry = receive()
		send(proposal(fmt.Sprintf(buyResponse, 50)))
		receive()
	}}
	r := newRig(t, launcher, true)
	report, err := r.runner.Run(context.Background(), review.Spec{ID: "S-1", Kind: rules.Scheduled})
	if err != nil || retry["reason"] != "RULES" || report.Result.RuleTries != 1 {
		t.Fatalf("retry=%v report=%+v err=%v", retry, report, err)
	}
	if r.ledger.State("manager").Positions["IBE.MC"].Quantity() != 50 {
		t.Error("the corrected order should have been filled")
	}
}

func TestFailedReviewIsJournaledAndNotified(t *testing.T) {
	launcher := pipeLauncher{func(send func(string), receive func() map[string]any) { receive() }} // exits without a proposal
	r := newRig(t, launcher, true)
	report, err := r.runner.Run(context.Background(), review.Spec{ID: "S-1", Kind: rules.Scheduled})
	if err == nil || report.Outcome != "FAILED" {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	recent, _ := r.journal.Recent(context.Background(), 1)
	if recent[0].Review.Outcome != "FAILED" || recent[0].Review.Error == "" {
		t.Errorf("journal: %+v", recent)
	}
	if msgs := r.notifier.All(); len(msgs) != 1 || msgs[0].Priority != notify.High {
		t.Errorf("notifications: %+v", msgs)
	}
}

func TestNoAgentConfigured(t *testing.T) {
	r := newRig(t, review.ExecLauncher{}, true)
	if _, err := r.runner.Run(context.Background(), review.Spec{ID: "S-1", Kind: rules.Scheduled}); err == nil {
		t.Fatal("expected an error")
	}
	if msgs := r.notifier.All(); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "agent.command") {
		t.Errorf("notifications: %+v", msgs)
	}
}

// TestHelperAgent is not a test: ExecLauncher re-runs this binary as a tiny agent.
func TestHelperAgent(t *testing.T) {
	if os.Getenv("FEHU_HELPER_AGENT") != "1" {
		t.Skip("helper process")
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1<<20), 8<<20)
	scanner.Scan() // start
	fmt.Println(proposal(`{"marketView":"quiet","positionReviews":[],"newOrders":[],"cashDecision":{"action":"HOLD_CASH","rationale":"nothing to buy"}}`))
	scanner.Scan() // end
	os.Exit(0)
}

func TestRealSubprocessAgent(t *testing.T) {
	launcher := review.ExecLauncher{
		Command: []string{os.Args[0], "-test.run=TestHelperAgent"},
		Env:     []string{"FEHU_HELPER_AGENT=1"},
	}
	r := newRig(t, launcher, true)
	report, err := r.runner.Run(context.Background(), review.Spec{ID: "S-1", Kind: rules.Scheduled})
	if err != nil || report.Outcome != "COMPLETED" || report.Result.Response.MarketView != "quiet" {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}
