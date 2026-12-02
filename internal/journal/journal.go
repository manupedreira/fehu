// Package journal is the manager's memory: an append-only record of every
// review, its decisions and the investment theses it opened and closed, plus
// the full transcript of each conversation with the agent for auditing.
// It lives in its own database, apart from the ledger, which stays the single
// source of truth for money.
package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/ledger"
)

const schema = `
CREATE TABLE IF NOT EXISTS entries (
	seq           INTEGER PRIMARY KEY AUTOINCREMENT,
	at            TEXT NOT NULL,
	review_id     TEXT NOT NULL,
	kind          TEXT NOT NULL,
	instrument_id TEXT NOT NULL DEFAULT '',
	payload       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS entries_review ON entries(review_id);
CREATE INDEX IF NOT EXISTS entries_instrument ON entries(instrument_id, seq);
CREATE TABLE IF NOT EXISTS transcripts (
	seq       INTEGER PRIMARY KEY AUTOINCREMENT,
	at        TEXT NOT NULL,
	review_id TEXT NOT NULL,
	direction TEXT NOT NULL,
	line      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS transcripts_review ON transcripts(review_id);
CREATE TRIGGER IF NOT EXISTS entries_no_update BEFORE UPDATE ON entries BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
CREATE TRIGGER IF NOT EXISTS entries_no_delete BEFORE DELETE ON entries BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
CREATE TRIGGER IF NOT EXISTS transcripts_no_update BEFORE UPDATE ON transcripts BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
CREATE TRIGGER IF NOT EXISTS transcripts_no_delete BEFORE DELETE ON transcripts BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
`

const timeLayout = time.RFC3339Nano

// Entry kinds.
const (
	KindJob            = "JOB"
	KindReview         = "REVIEW"
	KindThesisOpened   = "THESIS_OPENED"
	KindThesisReviewed = "THESIS_REVIEWED"
	KindThesisClosed   = "THESIS_CLOSED"
	KindCashDecision   = "CASH_DECISION"
	KindOrderAccepted  = "ORDER_ACCEPTED"
	KindOrderRefused   = "ORDER_REFUSED"
)

type Journal struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Journal, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create journal schema: %w", err)
	}
	return &Journal{db: db}, nil
}

func (j *Journal) Close() error { return j.db.Close() }

// ReviewRecord is the outcome of one review.
type ReviewRecord struct {
	ID         string
	Kind       string
	Trigger    string
	Outcome    string // COMPLETED or FAILED
	Error      string
	MarketView string
	Tokens     int
	ToolCalls  int
	RuleTries  int
}

type Entry struct {
	Seq          int64
	At           time.Time
	ReviewID     string
	Kind         string
	InstrumentID string
	Payload      json.RawMessage
}

// Transcript returns a function suitable for agent.Session.Audit that stores
// every line of the review's conversation. Failures are reported through onError.
func (j *Journal) Transcript(ctx context.Context, reviewID string, now func() time.Time, onError func(error)) func(direction string, line []byte) {
	return func(direction string, line []byte) {
		_, err := j.db.ExecContext(ctx, `INSERT INTO transcripts(at, review_id, direction, line) VALUES (?,?,?,?)`,
			now().UTC().Format(timeLayout), reviewID, direction, string(line))
		if err != nil && onError != nil {
			onError(err)
		}
	}
}

type pending struct {
	kind, instrument string
	payload          any
}

// RecordReview stores a finished review and everything it decided, in one
// transaction. result is nil when the review failed.
func (j *Journal) RecordReview(ctx context.Context, at time.Time, rec ReviewRecord, result *agent.Result) error {
	items := []pending{{KindReview, "", rec}}
	if result != nil {
		items = append(items, decisionEntries(rec.Kind, *result)...)
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range items {
		payload, err := json.Marshal(item.payload)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entries(at, review_id, kind, instrument_id, payload) VALUES (?,?,?,?,?)`,
			at.UTC().Format(timeLayout), rec.ID, item.kind, item.instrument, string(payload)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func decisionEntries(reviewKind string, result agent.Result) []pending {
	var items []pending
	bySource := map[string]int{}
	for i, order := range result.Orders {
		bySource[order.Source] = i
	}
	closed := func(source string) bool {
		i, ok := bySource[source]
		return ok && result.Decisions[i].Accepted() && result.Orders[i].Side == ledger.Sell
	}

	for i, review := range result.Response.PositionReviews {
		source := fmt.Sprintf("positionReviews[%d]", i)
		items = append(items, pending{KindThesisReviewed, review.InstrumentID, map[string]any{
			"action": review.Action, "stillValid": review.ThesisStillValid != nil && *review.ThesisStillValid, "rationale": review.Rationale}})
		if review.Action == "SELL" && closed(source) {
			items = append(items, pending{KindThesisClosed, review.InstrumentID, map[string]any{"reason": review.Rationale}})
		}
	}
	for i, order := range result.Orders {
		decision := result.Decisions[i]
		base := map[string]any{"reviewKind": reviewKind, "source": order.Source, "side": order.Side, "quantity": order.Quantity, "orderType": order.OrderType, "rationale": order.Rationale}
		if decision.Accepted() {
			items = append(items, pending{KindOrderAccepted, order.InstrumentID, base})
			if order.Thesis != nil && order.Side == ledger.Buy {
				items = append(items, pending{KindThesisOpened, order.InstrumentID, map[string]any{
					"thesis": order.Thesis.Thesis, "horizon": order.Thesis.Horizon,
					"confidence": order.Thesis.Confidence, "invalidation": order.Thesis.Invalidation}})
			}
			continue
		}
		var reasons []string
		for _, v := range decision.Violations {
			reasons = append(reasons, v.Code+": "+v.Message)
		}
		base["violations"] = reasons
		items = append(items, pending{KindOrderRefused, order.InstrumentID, base})
	}
	items = append(items, pending{KindCashDecision, "", result.Response.CashDecision})
	return items
}

// Thesis is an open investment thesis, rebuilt from the entries.
type Thesis struct {
	InstrumentID   string
	OpenedAt       time.Time
	ReviewID       string
	Thesis         string
	Horizon        string
	Confidence     float64
	Invalidation   string
	LastReviewedAt time.Time
	StillValid     bool
	LastRationale  string
}

func (j *Journal) scan(rows *sql.Rows) ([]Entry, error) {
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at, payload string
		if err := rows.Scan(&e.Seq, &at, &e.ReviewID, &e.Kind, &e.InstrumentID, &payload); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(timeLayout, at)
		e.Payload = json.RawMessage(payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

// OpenTheses returns the theses that have been opened and not closed, ordered
// by instrument id.
func (j *Journal) OpenTheses(ctx context.Context) ([]Thesis, error) {
	rows, err := j.db.QueryContext(ctx, `SELECT seq, at, review_id, kind, instrument_id, payload FROM entries
		WHERE kind IN (?,?,?) ORDER BY seq`, KindThesisOpened, KindThesisReviewed, KindThesisClosed)
	if err != nil {
		return nil, err
	}
	entries, err := j.scan(rows)
	if err != nil {
		return nil, err
	}
	open := map[string]*Thesis{}
	for _, e := range entries {
		switch e.Kind {
		case KindThesisOpened:
			var p struct {
				Thesis, Horizon, Invalidation string
				Confidence                    float64
			}
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return nil, err
			}
			t := open[e.InstrumentID]
			if t == nil {
				t = &Thesis{InstrumentID: e.InstrumentID, OpenedAt: e.At}
				open[e.InstrumentID] = t
			}
			t.ReviewID, t.Thesis, t.Horizon, t.Confidence, t.Invalidation = e.ReviewID, p.Thesis, p.Horizon, p.Confidence, p.Invalidation
			t.StillValid = true
		case KindThesisReviewed:
			if t := open[e.InstrumentID]; t != nil {
				var p struct {
					StillValid bool
					Rationale  string
				}
				if err := json.Unmarshal(e.Payload, &p); err != nil {
					return nil, err
				}
				t.LastReviewedAt, t.StillValid, t.LastRationale = e.At, p.StillValid, p.Rationale
			}
		case KindThesisClosed:
			delete(open, e.InstrumentID)
		}
	}
	out := make([]Thesis, 0, len(open))
	for _, t := range open {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].InstrumentID < out[k].InstrumentID })
	return out, nil
}

// ReviewSummary is one past review with the entries it produced.
type ReviewSummary struct {
	At        time.Time
	Review    ReviewRecord
	Decisions []Entry
}

// Recent returns the last n reviews, oldest first, each with its decisions.
func (j *Journal) Recent(ctx context.Context, n int) ([]ReviewSummary, error) {
	rows, err := j.db.QueryContext(ctx, `SELECT seq, at, review_id, kind, instrument_id, payload FROM entries
		WHERE kind = ? ORDER BY seq DESC LIMIT ?`, KindReview, n)
	if err != nil {
		return nil, err
	}
	reviews, err := j.scan(rows)
	if err != nil {
		return nil, err
	}
	var out []ReviewSummary
	for i := len(reviews) - 1; i >= 0; i-- {
		r := reviews[i]
		summary := ReviewSummary{At: r.At}
		if err := json.Unmarshal(r.Payload, &summary.Review); err != nil {
			return nil, err
		}
		rows, err := j.db.QueryContext(ctx, `SELECT seq, at, review_id, kind, instrument_id, payload FROM entries
			WHERE review_id = ? AND kind <> ? ORDER BY seq`, r.ReviewID, KindReview)
		if err != nil {
			return nil, err
		}
		if summary.Decisions, err = j.scan(rows); err != nil {
			return nil, err
		}
		out = append(out, summary)
	}
	return out, nil
}

// Transcript returns the stored conversation of a review, one line per message.
func (j *Journal) TranscriptOf(ctx context.Context, reviewID string) ([]string, error) {
	rows, err := j.db.QueryContext(ctx, `SELECT direction, line FROM transcripts WHERE review_id = ? ORDER BY seq`, reviewID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var direction, line string
		if err := rows.Scan(&direction, &line); err != nil {
			return nil, err
		}
		out = append(out, direction+" "+strings.TrimSpace(line))
	}
	return out, rows.Err()
}

// RecordJob marks a scheduled slot as handled (run, skipped or missed) so it
// is never repeated after a restart.
func (j *Journal) RecordJob(ctx context.Context, at time.Time, id, outcome, detail string) error {
	payload, _ := json.Marshal(map[string]string{"outcome": outcome, "detail": detail})
	_, err := j.db.ExecContext(ctx, `INSERT INTO entries(at, review_id, kind, instrument_id, payload) VALUES (?,?,?,?,?)`,
		at.UTC().Format(timeLayout), id, KindJob, "", string(payload))
	return err
}

// Handled reports whether anything has been recorded under the id: a review
// or a job.
func (j *Journal) Handled(ctx context.Context, id string) (bool, error) {
	var n int
	err := j.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE review_id = ? AND kind IN (?,?)`, id, KindReview, KindJob).Scan(&n)
	return n > 0, err
}

// CountAccepted counts orders the rules engine accepted in reviews of the
// given kind within [from, to). It backs the scheduled-review quota.
func (j *Journal) CountAccepted(ctx context.Context, reviewKind string, from, to time.Time) (int, error) {
	var n int
	err := j.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE kind = ? AND at >= ? AND at < ?
		AND json_extract(payload, '$.reviewKind') = ?`, KindOrderAccepted,
		from.UTC().Format(timeLayout), to.UTC().Format(timeLayout), reviewKind).Scan(&n)
	return n, err
}
