package scheduler_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/manupedreira/fehu/internal/calendar"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/notify"
	"github.com/manupedreira/fehu/internal/review"
	"github.com/manupedreira/fehu/internal/scheduler"
)

var madrid, _ = time.LoadLocation("Europe/Madrid")

type fakeReviewer struct{ ran []string }

func (f *fakeReviewer) Run(_ context.Context, spec review.Spec) (review.Report, error) {
	f.ran = append(f.ran, spec.ID)
	return review.Report{Spec: spec, Outcome: "COMPLETED"}, nil
}

type rig struct {
	s        *scheduler.Scheduler
	reviewer *fakeReviewer
	notifier *notify.Recorder
	now      time.Time
	screens  int
}

func newRig(t *testing.T, now time.Time) *rig {
	t.Helper()
	j, err := journal.Open(context.Background(), filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	cal, err := calendar.New()
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{reviewer: &fakeReviewer{}, notifier: &notify.Recorder{}, now: now}
	r.s = &scheduler.Scheduler{
		Location: madrid, Reviews: []string{"08:30", "15:00", "22:30"}, WeeklyScreening: "SUN 22:00",
		MaxMissedAge: 2 * time.Hour, Exchanges: []string{"MC", "US"}, Calendar: cal,
		Reviewer: r.reviewer, Journal: j, Notifier: r.notifier, Now: func() time.Time { return r.now },
		ScreenJob: func(context.Context) error { r.screens++; return nil },
	}
	return r
}

func at(day, hour, minute int) time.Time { // January 2027, Madrid time
	return time.Date(2027, 1, day, hour, minute, 0, 0, madrid)
}

func tick(t *testing.T, r *rig) {
	t.Helper()
	if err := r.s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRunsEachSlotOnceWhenOnTime(t *testing.T) {
	r := newRig(t, at(12, 8, 30)) // Tuesday
	tick(t, r)
	tick(t, r)
	if len(r.reviewer.ran) != 1 || r.reviewer.ran[0] != "S-2027-01-12-0830" {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
	r.now = at(12, 15, 1)
	tick(t, r)
	r.now = at(12, 22, 30)
	tick(t, r)
	if len(r.reviewer.ran) != 3 {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
}

func TestNothingBeforeTheFirstSlotExceptEarlierOnesAreHandled(t *testing.T) {
	r := newRig(t, at(12, 7, 0))
	tick(t, r)
	// Yesterday's 22:30 is far too old: it is recorded as missed, not run.
	if len(r.reviewer.ran) != 0 {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
}

func TestRestartCatchesUpARecentReviewWhileAMarketIsOpen(t *testing.T) {
	r := newRig(t, at(12, 10, 0)) // 08:30 slot is 90 minutes old and Madrid is open
	tick(t, r)
	if len(r.reviewer.ran) != 1 || r.reviewer.ran[0] != "S-2027-01-12-0830" {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
}

func TestStaleReviewIsMissedAndNotified(t *testing.T) {
	r := newRig(t, at(12, 12, 0)) // the 08:30 slot is 3.5 hours old
	tick(t, r)
	if len(r.reviewer.ran) != 0 {
		t.Fatalf("a stale review must not run: %v", r.reviewer.ran)
	}
	if msgs := r.notifier.All(); len(msgs) == 0 || msgs[0].Title != "Review missed" || msgs[0].Priority != notify.High {
		t.Fatalf("notifications: %+v", msgs)
	}
	before := len(r.notifier.All())
	tick(t, r) // recorded, so it is not announced again
	if len(r.notifier.All()) != before {
		t.Error("a missed slot must be reported once")
	}
}

func TestRecentReviewIsMissedWhenNoMarketIsOpen(t *testing.T) {
	r := newRig(t, at(12, 22, 50)) // the 22:30 slot is 20 minutes late; Madrid and New York are closed
	tick(t, r)
	for _, id := range r.reviewer.ran {
		if id == "S-2027-01-12-2230" {
			t.Fatal("should not run late with every market closed")
		}
	}
}

func TestNoReviewsOnWeekends(t *testing.T) {
	r := newRig(t, at(16, 8, 30)) // Saturday
	tick(t, r)
	if len(r.reviewer.ran) != 0 {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
}

func TestNoReviewOnAHolidayEveryMarketObserves(t *testing.T) {
	r := newRig(t, time.Date(2027, 12, 25, 8, 30, 0, 0, madrid)) // Saturday anyway; use Good Friday 2027 instead
	r.now = time.Date(2027, 3, 26, 8, 30, 0, 0, madrid)          // Good Friday: Madrid closed; New York closed
	tick(t, r)
	if len(r.reviewer.ran) != 0 {
		t.Fatalf("ran %v", r.reviewer.ran)
	}
}

func TestWeeklyScreenRunsOnceEvenWhenLate(t *testing.T) {
	r := newRig(t, at(17, 23, 40)) // Sunday, 100 minutes after the 22:00 slot
	tick(t, r)
	tick(t, r)
	if r.screens != 1 {
		t.Fatalf("screen ran %d times", r.screens)
	}
}

func TestFailingScreenIsReportedOnce(t *testing.T) {
	r := newRig(t, at(17, 22, 5))
	r.s.ScreenJob = func(context.Context) error { return errors.New("provider down") }
	tick(t, r)
	tick(t, r)
	msgs := r.notifier.All()
	if len(msgs) != 1 || msgs[0].Title != "Weekly screen failed" {
		t.Fatalf("notifications: %+v", msgs)
	}
}

func TestBadScheduleIsAnError(t *testing.T) {
	r := newRig(t, at(12, 9, 0))
	r.s.Reviews = []string{"25:99"}
	if err := r.s.Tick(context.Background()); err == nil {
		t.Error("expected an error for a bad time")
	}
	r.s.Reviews = nil
	r.s.WeeklyScreening = "SOMEDAY"
	if err := r.s.Tick(context.Background()); err == nil {
		t.Error("expected an error for a bad weekly schedule")
	}
}

func TestRunStopsWithItsContext(t *testing.T) {
	r := newRig(t, at(12, 8, 30))
	r.s.PollEvery = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { r.s.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if len(r.reviewer.ran) != 1 {
		t.Errorf("ran %v", r.reviewer.ran)
	}
}
