// Package scheduler starts the reviews and the weekly screen at the times in
// the configuration. It polls the clock instead of sleeping until a deadline,
// so a machine that sleeps, a clock adjustment or a restart cannot make it
// miss a slot silently: every slot is recorded in the journal as run, skipped
// or missed, and nothing is replayed with stale data.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/notify"
	"github.com/manupedreira/fehu/internal/review"
	"github.com/manupedreira/fehu/internal/rules"
)

type Reviewer interface {
	Run(ctx context.Context, spec review.Spec) (review.Report, error)
}

type Scheduler struct {
	Location *time.Location
	// Reviews are the daily review times, "HH:MM" in Location.
	Reviews []string
	// WeeklyScreening is "DAY HH:MM", for example "SUN 22:00". Empty disables it.
	WeeklyScreening string
	// MaxMissedAge is how late a review may start after a restart or a stall.
	MaxMissedAge time.Duration
	// OnTimeWindow is the lateness that still counts as on time. Default 2 minutes.
	OnTimeWindow time.Duration
	// Exchanges are the exchanges of the universe; a business day is one on
	// which at least one of them opens. Empty means every weekday.
	Exchanges []string
	Calendar  data.MarketCalendar

	Reviewer  Reviewer
	ScreenJob func(ctx context.Context) error
	Journal   *journal.Journal
	Notifier  notify.Notifier
	Logger    *slog.Logger
	Now       func() time.Time
	// PollEvery is how often Run looks at the clock. Default 30 seconds.
	PollEvery time.Duration
}

type slot struct {
	id     string
	at     time.Time
	screen bool
}

func (s *Scheduler) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// Run polls until the context ends. The first pass happens at once, which
// handles whatever was due while the service was down.
func (s *Scheduler) Run(ctx context.Context) {
	every := s.PollEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		s.safeTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) safeTick(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			s.logger().Error("scheduler pass crashed", "panic", r)
			s.Notifier.Notify(ctx, notify.Message{Title: "Scheduler error", Priority: notify.High, Body: fmt.Sprint(r)})
		}
	}()
	if err := s.Tick(ctx); err != nil {
		s.logger().Error("scheduler pass", "error", err)
	}
}

// Tick handles every slot of yesterday and today that is due and not yet recorded.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.Now()
	slots, err := s.dueSlots(now)
	if err != nil {
		return err
	}
	for _, sl := range slots {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done, err := s.Journal.Handled(ctx, sl.id)
		if err != nil {
			return err
		}
		if done {
			continue
		}
		if err := s.handle(ctx, now, sl); err != nil {
			s.logger().Error("slot failed", "slot", sl.id, "error", err)
		}
	}
	return nil
}

func (s *Scheduler) handle(ctx context.Context, now time.Time, sl slot) error {
	if sl.screen {
		return s.handleScreen(ctx, now, sl)
	}
	if !s.businessDay(sl.at) {
		return s.Journal.RecordJob(ctx, now, sl.id, "SKIPPED", "not a business day")
	}
	onTime := s.OnTimeWindow
	if onTime <= 0 {
		onTime = 2 * time.Minute
	}
	age := now.Sub(sl.at)
	switch {
	case age <= onTime:
	case age <= s.MaxMissedAge && s.anyOpen(now):
	default:
		reason := fmt.Sprintf("%s late and no relevant market is open or it is too old", age.Round(time.Minute))
		if err := s.Journal.RecordJob(ctx, now, sl.id, "MISSED", reason); err != nil {
			return err
		}
		s.Notifier.Notify(ctx, notify.Message{Title: "Review missed", Priority: notify.High,
			Body: fmt.Sprintf("%s was not run: %s", sl.id, reason)})
		return nil
	}
	report, err := s.Reviewer.Run(ctx, review.Spec{ID: sl.id, Kind: rules.Scheduled})
	// Mark the slot handled whatever happened, so a review whose own
	// journaling failed can never be started again every few seconds.
	outcome := report.Outcome
	if outcome == "" {
		outcome = "RAN"
	}
	if jerr := s.Journal.RecordJob(ctx, s.Now(), sl.id, outcome, ""); jerr != nil {
		return jerr
	}
	return err // failures are already journaled and notified by the runner
}

func (s *Scheduler) handleScreen(ctx context.Context, now time.Time, sl slot) error {
	if s.ScreenJob == nil {
		return s.Journal.RecordJob(ctx, now, sl.id, "SKIPPED", "no screen job configured")
	}
	if err := s.ScreenJob(ctx); err != nil {
		if jerr := s.Journal.RecordJob(ctx, now, sl.id, "FAILED", err.Error()); jerr != nil {
			return jerr
		}
		s.Notifier.Notify(ctx, notify.Message{Title: "Weekly screen failed", Priority: notify.High, Body: err.Error()})
		return err
	}
	return s.Journal.RecordJob(ctx, now, sl.id, "COMPLETED", "")
}

func (s *Scheduler) dueSlots(now time.Time) ([]slot, error) {
	local := now.In(s.Location)
	var out []slot
	for back := 1; back >= 0; back-- {
		day := time.Date(local.Year(), local.Month(), local.Day()-back, 0, 0, 0, 0, s.Location)
		for _, hm := range s.Reviews {
			at, err := atTime(day, hm)
			if err != nil {
				return nil, err
			}
			if !at.After(now) {
				out = append(out, slot{id: "S-" + at.Format("2006-01-02-1504"), at: at})
			}
		}
		if s.WeeklyScreening != "" {
			weekday, hm, err := parseWeekly(s.WeeklyScreening)
			if err != nil {
				return nil, err
			}
			if day.Weekday() == weekday {
				at, err := atTime(day, hm)
				if err != nil {
					return nil, err
				}
				if !at.After(now) {
					out = append(out, slot{id: "W-" + at.Format("2006-01-02-1504"), at: at, screen: true})
				}
			}
		}
	}
	return out, nil
}

func atTime(day time.Time, hm string) (time.Time, error) {
	t, err := time.Parse("15:04", hm)
	if err != nil {
		return time.Time{}, fmt.Errorf("schedule time %q must be HH:MM", hm)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), 0, 0, day.Location()), nil
}

var weekdays = map[string]time.Weekday{"SUN": time.Sunday, "MON": time.Monday, "TUE": time.Tuesday,
	"WED": time.Wednesday, "THU": time.Thursday, "FRI": time.Friday, "SAT": time.Saturday}

func parseWeekly(text string) (time.Weekday, string, error) {
	parts := strings.Fields(text)
	if len(parts) != 2 {
		return 0, "", fmt.Errorf("weekly schedule %q must look like \"SUN 22:00\"", text)
	}
	weekday, ok := weekdays[strings.ToUpper(parts[0])]
	if !ok {
		return 0, "", fmt.Errorf("weekly schedule %q has an unknown day", text)
	}
	return weekday, parts[1], nil
}

// businessDay is true when at least one exchange of the universe opens on the
// local day of t. With no exchanges or calendar it is every weekday.
func (s *Scheduler) businessDay(t time.Time) bool {
	local := t.In(s.Location)
	if len(s.Exchanges) == 0 || s.Calendar == nil {
		return local.Weekday() != time.Saturday && local.Weekday() != time.Sunday
	}
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, s.Location)
	end := start.AddDate(0, 0, 1)
	for _, exchange := range s.Exchanges {
		next := s.Calendar.NextOpen(exchange, start.Add(-time.Nanosecond))
		if !next.IsZero() && next.Before(end) {
			return true
		}
	}
	return false
}

func (s *Scheduler) anyOpen(at time.Time) bool {
	if len(s.Exchanges) == 0 || s.Calendar == nil {
		return true
	}
	for _, exchange := range s.Exchanges {
		if s.Calendar.IsOpen(exchange, at) {
			return true
		}
	}
	return false
}
