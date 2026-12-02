// Package notify defines how the service tells the user something happened.
// The ntfy and external liveness senders come later; they implement Notifier.
package notify

import (
	"context"
	"log/slog"
	"sync"
)

type Priority int

const (
	Normal Priority = iota
	High
)

type Message struct {
	Title    string
	Body     string
	Priority Priority
}

type Notifier interface {
	Notify(ctx context.Context, m Message)
}

// Log writes notifications to the structured log. It is the fallback when no
// other channel is configured.
type Log struct{ Logger *slog.Logger }

func (l Log) Notify(_ context.Context, m Message) {
	logger := l.Logger
	if logger == nil {
		logger = slog.Default()
	}
	level := slog.LevelInfo
	if m.Priority == High {
		level = slog.LevelWarn
	}
	logger.Log(context.Background(), level, "notification", "title", m.Title, "body", m.Body)
}

// Recorder keeps notifications in memory. It is for tests.
type Recorder struct {
	mu       sync.Mutex
	Messages []Message
}

func (r *Recorder) Notify(_ context.Context, m Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Messages = append(r.Messages, m)
}

func (r *Recorder) All() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.Messages...)
}
