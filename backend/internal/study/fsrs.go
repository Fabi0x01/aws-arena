package study

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// FSRS-4.5 default 17 weights.
var defaultWeights = [17]float64{
	0.4, 0.6, 2.4, 5.8,
	4.93, 0.94, 0.86, 0.01,
	1.49, 0.14, 0.94, 2.18,
	0.05, 0.34, 1.26, 0.29,
	2.61,
}

const (
	RatingAgain = 1
	RatingHard  = 2
	RatingGood  = 3
	RatingEasy  = 4

	StateNew        = "new"
	StateLearning   = "learning"
	StateReview     = "review"
	StateRelearning = "relearning"

	desiredRetention = 0.9
	maximumInterval  = 36500.0
	fsrsFactor       = 19.0 / 81.0 // so (1 + factor*S/S)^-0.5 == 0.9
	fsrsDecay        = -0.5
)

var ErrInvalidRating = errors.New("rating must be 1 (Again), 2 (Hard), 3 (Good), or 4 (Easy)")

// CardState holds the persisted FSRS-4.5 memory state for a single flashcard.
type CardState struct {
	CardID        string  `json:"card_id"`
	Stability     float64 `json:"stability"`
	Difficulty    float64 `json:"difficulty"`
	ElapsedDays   float64 `json:"elapsed_days"`
	ScheduledDays float64 `json:"scheduled_days"`
	Reps          int     `json:"reps"`
	Lapses        int     `json:"lapses"`
	State         string  `json:"state"`
	DueAt         string  `json:"due_at"`
	LastReviewAt  string  `json:"last_review_at,omitempty"`
}

func NewCardState(cardID string, now time.Time) CardState {
	return CardState{
		CardID: cardID,
		State:  StateNew,
		DueAt:  now.UTC().Format(time.RFC3339),
	}
}

func clampDifficulty(d float64) float64 {
	if d < 1.0 {
		return 1.0
	}
	if d > 10.0 {
		return 10.0
	}
	return d
}

func initStability(rating int) float64 {
	return math.Max(defaultWeights[rating-1], 0.1)
}

func initDifficulty(rating int) float64 {
	return clampDifficulty(defaultWeights[4] - defaultWeights[5]*float64(rating-3))
}

func nextDifficulty(d float64, rating int) float64 {
	nextD := d - defaultWeights[6]*float64(rating-3)
	// Mean reversion toward initDifficulty(Good) (w[4]).
	reverted := defaultWeights[7]*initDifficulty(RatingGood) + (1.0-defaultWeights[7])*nextD
	return clampDifficulty(reverted)
}

func forgettingCurve(elapsedDays, stability float64) float64 {
	if stability <= 0 {
		return 0
	}
	return math.Pow(1.0+fsrsFactor*elapsedDays/stability, fsrsDecay)
}

func nextIntervalDays(stability float64) float64 {
	ivl := stability / fsrsFactor * (math.Pow(desiredRetention, 1.0/fsrsDecay) - 1.0)
	return math.Min(math.Max(math.Round(ivl), 1.0), maximumInterval)
}

func nextRecallStability(d, s, r float64, rating int) float64 {
	hardPenalty := 1.0
	if rating == RatingHard {
		hardPenalty = defaultWeights[15]
	}
	easyBonus := 1.0
	if rating == RatingEasy {
		easyBonus = defaultWeights[16]
	}
	gain := math.Exp(defaultWeights[8]) *
		(11.0 - d) *
		math.Pow(s, -defaultWeights[9]) *
		(math.Exp((1.0-r)*defaultWeights[10]) - 1.0) *
		hardPenalty *
		easyBonus
	return math.Max(s*(1.0+gain), 0.1)
}

func nextForgetStability(d, s, r float64) float64 {
	next := defaultWeights[11] *
		math.Pow(d, -defaultWeights[12]) *
		(math.Pow(s+1.0, defaultWeights[13]) - 1.0) *
		math.Exp((1.0-r)*defaultWeights[14])
	return math.Max(math.Min(next, s), 0.1)
}

// FormatInterval renders a human-readable FSRS interval badge ("1m", "5m", "10m", "3d", "2mo", "1.2y").
func FormatInterval(d time.Duration) string {
	if d < time.Hour {
		mins := int(math.Round(d.Minutes()))
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("%dm", mins)
	}
	days := d.Hours() / 24.0
	if days < 1 {
		hrs := int(math.Round(d.Hours()))
		if hrs < 1 {
			hrs = 1
		}
		return fmt.Sprintf("%dh", hrs)
	}
	if days < 30 {
		return fmt.Sprintf("%dd", int(math.Round(days)))
	}
	if days < 365 {
		months := math.Round(days / 30.0)
		if months < 1 {
			months = 1
		}
		return fmt.Sprintf("%dmo", int(months))
	}
	years := days / 365.0
	return fmt.Sprintf("%.1fy", years)
}

// Schedule computes the next FSRS-4.5 CardState and formatted interval label for the given rating.
func Schedule(card CardState, rating int, now time.Time) (CardState, string, error) {
	if rating < RatingAgain || rating > RatingEasy {
		return CardState{}, "", ErrInvalidRating
	}
	now = now.UTC()
	out := card
	if out.State == "" {
		out.State = StateNew
	}

	var elapsed float64
	if out.LastReviewAt != "" {
		if t, err := time.Parse(time.RFC3339, out.LastReviewAt); err == nil {
			elapsed = math.Max(0, now.Sub(t).Hours()/24.0)
		}
	}
	out.ElapsedDays = elapsed
	out.LastReviewAt = now.Format(time.RFC3339)
	out.Reps++

	var dur time.Duration
	switch out.State {
	case StateNew:
		s := initStability(rating)
		d := initDifficulty(rating)
		out.Stability = s
		out.Difficulty = d
		switch rating {
		case RatingAgain:
			out.State = StateLearning
			dur = time.Minute
			out.ScheduledDays = dur.Hours() / 24.0
		case RatingHard:
			out.State = StateLearning
			dur = 5 * time.Minute
			out.ScheduledDays = dur.Hours() / 24.0
		case RatingGood:
			out.State = StateReview
			days := math.Max(1.0, math.Round(s))
			out.ScheduledDays = days
			dur = time.Duration(days*24) * time.Hour
		case RatingEasy:
			out.State = StateReview
			goodDays := math.Max(1.0, math.Round(initStability(RatingGood)))
			days := math.Max(goodDays+1.0, math.Round(s*defaultWeights[16]))
			days = math.Min(days, maximumInterval)
			out.ScheduledDays = days
			dur = time.Duration(days*24) * time.Hour
		}

	case StateLearning, StateRelearning:
		s := math.Max(out.Stability, 0.1)
		d := out.Difficulty
		if d == 0 {
			d = initDifficulty(RatingGood)
		}
		d = nextDifficulty(d, rating)
		out.Difficulty = d
		switch rating {
		case RatingAgain:
			if out.State == StateRelearning {
				out.Lapses++
			}
			out.Stability = math.Max(initStability(RatingAgain), 0.1)
			dur = time.Minute
			out.ScheduledDays = dur.Hours() / 24.0
		case RatingHard:
			out.Stability = s
			dur = 5 * time.Minute
			out.ScheduledDays = dur.Hours() / 24.0
		case RatingGood:
			out.State = StateReview
			out.Stability = s
			days := math.Max(1.0, nextIntervalDays(s))
			out.ScheduledDays = days
			dur = time.Duration(days*24) * time.Hour
		case RatingEasy:
			out.State = StateReview
			newS := math.Max(s*defaultWeights[16], s+0.5)
			out.Stability = newS
			goodDays := math.Max(1.0, nextIntervalDays(s))
			days := math.Max(goodDays+1.0, nextIntervalDays(newS))
			days = math.Min(days, maximumInterval)
			out.ScheduledDays = days
			dur = time.Duration(days*24) * time.Hour
		}

	default: // StateReview
		s := math.Max(out.Stability, 0.1)
		d := out.Difficulty
		if d == 0 {
			d = initDifficulty(RatingGood)
		}
		r := forgettingCurve(elapsed, s)
		newD := nextDifficulty(d, rating)
		out.Difficulty = newD

		if rating == RatingAgain {
			out.Lapses++
			out.State = StateRelearning
			out.Stability = nextForgetStability(d, s, r)
			dur = 10 * time.Minute
			out.ScheduledDays = dur.Hours() / 24.0
		} else {
			out.State = StateReview
			hardS := nextRecallStability(d, s, r, RatingHard)
			goodS := nextRecallStability(d, s, r, RatingGood)
			easyS := nextRecallStability(d, s, r, RatingEasy)

			hardDays := math.Max(1.0, nextIntervalDays(hardS))
			goodDays := math.Max(hardDays, nextIntervalDays(goodS))
			if goodDays <= hardDays {
				goodDays = math.Min(hardDays+1.0, maximumInterval)
			}
			easyDays := math.Max(goodDays+1.0, nextIntervalDays(easyS))
			easyDays = math.Min(easyDays, maximumInterval)

			switch rating {
			case RatingHard:
				out.Stability = hardS
				out.ScheduledDays = hardDays
				dur = time.Duration(hardDays*24) * time.Hour
			case RatingGood:
				out.Stability = goodS
				out.ScheduledDays = goodDays
				dur = time.Duration(goodDays*24) * time.Hour
			case RatingEasy:
				out.Stability = easyS
				out.ScheduledDays = easyDays
				dur = time.Duration(easyDays*24) * time.Hour
			}
		}
	}

	out.DueAt = now.Add(dur).Format(time.RFC3339)
	return out, FormatInterval(dur), nil
}

// PreviewRatings returns formatted next-interval strings keyed by rating 1..4.
func PreviewRatings(card CardState, now time.Time) map[int]string {
	out := make(map[int]string, 4)
	for r := RatingAgain; r <= RatingEasy; r++ {
		if _, label, err := Schedule(card, r, now); err == nil {
			out[r] = label
		}
	}
	return out
}
