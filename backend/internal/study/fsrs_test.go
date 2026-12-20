package study

import (
	"testing"
	"time"
)

func TestFSRSScheduleNewCardMonotonic(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	base := NewCardState("fc-saa-01", now)

	again, againLbl, err := Schedule(base, RatingAgain, now)
	if err != nil {
		t.Fatalf("Again: %v", err)
	}
	hard, hardLbl, err := Schedule(base, RatingHard, now)
	if err != nil {
		t.Fatalf("Hard: %v", err)
	}
	good, goodLbl, err := Schedule(base, RatingGood, now)
	if err != nil {
		t.Fatalf("Good: %v", err)
	}
	easy, easyLbl, err := Schedule(base, RatingEasy, now)
	if err != nil {
		t.Fatalf("Easy: %v", err)
	}

	if again.State != StateLearning || hard.State != StateLearning {
		t.Fatalf("expected Again/Hard on new card to enter learning, got %s/%s", again.State, hard.State)
	}
	if good.State != StateReview || easy.State != StateReview {
		t.Fatalf("expected Good/Easy on new card to enter review, got %s/%s", good.State, easy.State)
	}
	if !(again.ScheduledDays < hard.ScheduledDays && hard.ScheduledDays < good.ScheduledDays && good.ScheduledDays < easy.ScheduledDays) {
		t.Fatalf("expected strictly monotonic intervals: again=%v hard=%v good=%v easy=%v",
			again.ScheduledDays, hard.ScheduledDays, good.ScheduledDays, easy.ScheduledDays)
	}
	if againLbl == "" || hardLbl == "" || goodLbl == "" || easyLbl == "" {
		t.Fatalf("expected non-empty interval labels")
	}
	if _, _, err := Schedule(base, 0, now); err == nil {
		t.Fatalf("expected error for rating 0")
	}
	if _, _, err := Schedule(base, 5, now); err == nil {
		t.Fatalf("expected error for rating 5")
	}
}

func TestFSRSReviewLapseAndDifficultyClamping(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	card := NewCardState("fc-scs-01", now)

	// Graduate card with Good, then advance clock and review Good again -> longer interval.
	c1, _, err := Schedule(card, RatingGood, now)
	if err != nil {
		t.Fatal(err)
	}
	due1, _ := time.Parse(time.RFC3339, c1.DueAt)
	c2, _, err := Schedule(c1, RatingGood, due1)
	if err != nil {
		t.Fatal(err)
	}
	if c2.ScheduledDays <= c1.ScheduledDays {
		t.Fatalf("expected second Good interval (%v) > first (%v)", c2.ScheduledDays, c1.ScheduledDays)
	}
	if c2.Reps != 2 {
		t.Fatalf("expected reps=2, got %d", c2.Reps)
	}

	// Lapse with Again -> enters relearning, increments lapses, shrinks stability.
	due2, _ := time.Parse(time.RFC3339, c2.DueAt)
	cLapse, lbl, err := Schedule(c2, RatingAgain, due2)
	if err != nil {
		t.Fatal(err)
	}
	if cLapse.State != StateRelearning || cLapse.Lapses != 1 || lbl != "10m" {
		t.Fatalf("unexpected lapse state: %+v label=%s", cLapse, lbl)
	}
	if cLapse.Stability > c2.Stability {
		t.Fatalf("expected stability to decrease on lapse: %v -> %v", c2.Stability, cLapse.Stability)
	}

	// Difficulty always stays clamped in [1, 10].
	hi := c1
	for i := 0; i < 20; i++ {
		hi, _, _ = Schedule(hi, RatingAgain, due1.Add(time.Duration(i)*time.Minute))
		if hi.Difficulty < 1.0 || hi.Difficulty > 10.0 {
			t.Fatalf("difficulty out of bounds: %v", hi.Difficulty)
		}
	}
	lo := c1
	for i := 0; i < 20; i++ {
		lo, _, _ = Schedule(lo, RatingEasy, due1.Add(time.Duration(i*24)*time.Hour))
		if lo.Difficulty < 1.0 || lo.Difficulty > 10.0 {
			t.Fatalf("difficulty out of bounds: %v", lo.Difficulty)
		}
	}
}
