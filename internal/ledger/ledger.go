package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
	seq       INTEGER PRIMARY KEY AUTOINCREMENT,
	at        TEXT NOT NULL,
	portfolio TEXT NOT NULL,
	type      TEXT NOT NULL,
	payload   TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS events_no_update BEFORE UPDATE ON events
BEGIN SELECT RAISE(ABORT, 'events are append-only'); END;
CREATE TRIGGER IF NOT EXISTS events_no_delete BEFORE DELETE ON events
BEGIN SELECT RAISE(ABORT, 'events are append-only'); END;
`

const timeLayout = time.RFC3339Nano

type Ledger struct {
	mu     sync.Mutex
	db     *sql.DB
	states map[string]*State
}

func Open(ctx context.Context, path string) (*Ledger, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open ledger: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	l := &Ledger{db: db}
	if err := l.rebuild(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return l, nil
}

func (l *Ledger) Close() error {
	return l.db.Close()
}

func (l *Ledger) Append(ctx context.Context, at time.Time, portfolio string, payload Payload) (Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	raw, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("encode %s: %w", payload.EventType(), err)
	}

	state := l.states[portfolio]
	if state == nil {
		state = NewState(portfolio)
	}
	next := state.Clone()
	if err := next.Apply(at, payload); err != nil {
		return Event{}, err
	}

	at = at.UTC()
	result, err := l.db.ExecContext(ctx,
		`INSERT INTO events (at, portfolio, type, payload) VALUES (?, ?, ?, ?)`,
		at.Format(timeLayout), portfolio, string(payload.EventType()), string(raw))
	if err != nil {
		return Event{}, fmt.Errorf("append event: %w", err)
	}
	seq, err := result.LastInsertId()
	if err != nil {
		return Event{}, fmt.Errorf("append event: %w", err)
	}

	l.states[portfolio] = next
	return Event{Seq: seq, At: at, Portfolio: portfolio, Type: payload.EventType(), Payload: raw}, nil
}

func (l *Ledger) State(portfolio string) *State {
	l.mu.Lock()
	defer l.mu.Unlock()
	if state := l.states[portfolio]; state != nil {
		return state.Clone()
	}
	return NewState(portfolio)
}

func (l *Ledger) Events(ctx context.Context) ([]Event, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT seq, at, portfolio, type, payload FROM events ORDER BY seq`)
	if err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var (
			event   Event
			at      string
			eventTy string
			payload string
		)
		if err := rows.Scan(&event.Seq, &at, &event.Portfolio, &eventTy, &payload); err != nil {
			return nil, fmt.Errorf("read events: %w", err)
		}
		if event.At, err = time.Parse(timeLayout, at); err != nil {
			return nil, fmt.Errorf("event %d: %w", event.Seq, err)
		}
		event.Type = Type(eventTy)
		event.Payload = json.RawMessage(payload)
		events = append(events, event)
	}
	return events, rows.Err()
}

func (l *Ledger) rebuild(ctx context.Context) error {
	events, err := l.Events(ctx)
	if err != nil {
		return err
	}
	states, err := Replay(events)
	if err != nil {
		return err
	}
	l.states = states
	return nil
}

func Replay(events []Event) (map[string]*State, error) {
	states := map[string]*State{}
	for _, event := range events {
		payload, err := decodePayload(event.Type, event.Payload)
		if err != nil {
			return nil, fmt.Errorf("event %d: %w", event.Seq, err)
		}
		state := states[event.Portfolio]
		if state == nil {
			state = NewState(event.Portfolio)
			states[event.Portfolio] = state
		}
		if err := state.Apply(event.At, payload); err != nil {
			return nil, fmt.Errorf("event %d (%s): %w", event.Seq, event.Type, err)
		}
	}
	return states, nil
}
