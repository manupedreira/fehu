package journal_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
)

func open(t *testing.T) *journal.Journal {
	t.Helper()
	j, err := journal.Open(context.Background(), filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func yes() *bool { v := true; return &v }
func no() *bool  { v := false; return &v }

func buyResult(id string, accepted bool) agent.Result {
	order := agent.ProposedOrder{
		Order:  rules.Order{InstrumentID: id, Side: ledger.Buy, Quantity: 10},
		Source: "newOrders[0]", OrderType: "MARKET", Rationale: "cheap and growing",
		Thesis: &agent.NewOrder{InstrumentID: id, Thesis: "cheap and growing", Horizon: "1y", Confidence: 0.7, Invalidation: "margin falls"},
	}
	decision := rules.Decision{Order: order.Order}
	if !accepted {
		decision.Violations = []rules.Violation{{Code: rules.CodeSectorLimit, Message: "too much"}}
	}
	return agent.Result{
		Response: agent.Response{MarketView: "calm", CashDecision: agent.CashDecision{Action: "INVEST", Rationale: "deposit"}},
		Orders:   []agent.ProposedOrder{order}, Decisions: []rules.Decision{decision},
	}
}

func TestThesisLifecycle(t *testing.T) {
	ctx := context.Background()
	j := open(t)
	day := time.Date(2026, 12, 7, 8, 30, 0, 0, time.UTC)

	result := buyResult("IBE.MC", true)
	if err := j.RecordReview(ctx, day, journal.ReviewRecord{ID: "r1", Kind: "SCHEDULED", Outcome: "COMPLETED", MarketView: "calm"}, &result); err != nil {
		t.Fatal(err)
	}
	theses, err := j.OpenTheses(ctx)
	if err != nil || len(theses) != 1 || theses[0].InstrumentID != "IBE.MC" || theses[0].Invalidation != "margin falls" {
		t.Fatalf("theses=%+v err=%v", theses, err)
	}

	// Next review holds it and flags the thesis as broken.
	hold := agent.Result{Response: agent.Response{
		PositionReviews: []agent.PositionReview{{InstrumentID: "IBE.MC", Action: "HOLD", Rationale: "watching", ThesisStillValid: no()}},
		CashDecision:    agent.CashDecision{Action: "HOLD_CASH", Rationale: "waiting"},
	}}
	if err := j.RecordReview(ctx, day.Add(7*time.Hour), journal.ReviewRecord{ID: "r2", Outcome: "COMPLETED"}, &hold); err != nil {
		t.Fatal(err)
	}
	theses, _ = j.OpenTheses(ctx)
	if len(theses) != 1 || theses[0].StillValid || theses[0].LastRationale != "watching" {
		t.Fatalf("after hold: %+v", theses)
	}

	// An accepted sale closes it; a refused one does not.
	sell := func(accepted bool) agent.Result {
		order := agent.ProposedOrder{Order: rules.Order{InstrumentID: "IBE.MC", Side: ledger.Sell, Quantity: 10}, Source: "positionReviews[0]", OrderType: "MARKET"}
		decision := rules.Decision{Order: order.Order}
		if !accepted {
			decision.Violations = []rules.Violation{{Code: rules.CodeQuotaDaily, Message: "quota"}}
		}
		return agent.Result{
			Response: agent.Response{
				PositionReviews: []agent.PositionReview{{InstrumentID: "IBE.MC", Action: "SELL", Rationale: "thesis broken", ThesisStillValid: no()}},
				CashDecision:    agent.CashDecision{Action: "HOLD_CASH", Rationale: "r"}},
			Orders: []agent.ProposedOrder{order}, Decisions: []rules.Decision{decision},
		}
	}
	refused := sell(false)
	j.RecordReview(ctx, day.Add(8*time.Hour), journal.ReviewRecord{ID: "r3", Outcome: "COMPLETED"}, &refused)
	if theses, _ = j.OpenTheses(ctx); len(theses) != 1 {
		t.Fatal("a refused sale must not close the thesis")
	}
	done := sell(true)
	j.RecordReview(ctx, day.Add(9*time.Hour), journal.ReviewRecord{ID: "r4", Outcome: "COMPLETED"}, &done)
	if theses, _ = j.OpenTheses(ctx); len(theses) != 0 {
		t.Fatalf("thesis should be closed: %+v", theses)
	}
}

func TestRefusedBuyOpensNoThesis(t *testing.T) {
	ctx := context.Background()
	j := open(t)
	result := buyResult("IBE.MC", false)
	j.RecordReview(ctx, time.Now(), journal.ReviewRecord{ID: "r1", Outcome: "COMPLETED"}, &result)
	if theses, _ := j.OpenTheses(ctx); len(theses) != 0 {
		t.Errorf("unexpected thesis: %+v", theses)
	}
	recent, _ := j.Recent(ctx, 5)
	var refused bool
	for _, e := range recent[0].Decisions {
		refused = refused || e.Kind == journal.KindOrderRefused
	}
	if !refused {
		t.Error("the refusal should be journaled")
	}
}

func TestRecentAndFailedReviews(t *testing.T) {
	ctx := context.Background()
	j := open(t)
	start := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	for i, id := range []string{"a", "b", "c"} {
		rec := journal.ReviewRecord{ID: id, Kind: "SCHEDULED", Outcome: "COMPLETED"}
		if id == "b" {
			rec.Outcome, rec.Error = "FAILED", "schema"
			if err := j.RecordReview(ctx, start.Add(time.Duration(i)*time.Hour), rec, nil); err != nil {
				t.Fatal(err)
			}
			continue
		}
		result := agent.Result{Response: agent.Response{CashDecision: agent.CashDecision{Action: "HOLD_CASH", Rationale: "r"}}}
		j.RecordReview(ctx, start.Add(time.Duration(i)*time.Hour), rec, &result)
	}
	recent, err := j.Recent(ctx, 2)
	if err != nil || len(recent) != 2 || recent[0].Review.ID != "b" || recent[1].Review.ID != "c" || recent[0].Review.Error != "schema" {
		t.Fatalf("recent=%+v err=%v", recent, err)
	}
}

func TestTranscriptAndAppendOnly(t *testing.T) {
	ctx := context.Background()
	j := open(t)
	audit := j.Transcript(ctx, "r1", time.Now, func(err error) { t.Error(err) })
	audit("to-agent", []byte(`{"type":"start"}`))
	audit("from-agent", []byte(`{"type":"proposal"}`))
	lines, err := j.TranscriptOf(ctx, "r1")
	if err != nil || len(lines) != 2 || lines[0] != `to-agent {"type":"start"}` {
		t.Fatalf("lines=%v err=%v", lines, err)
	}
}
