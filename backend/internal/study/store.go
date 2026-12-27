package study

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

var (
	ErrCardNotFound     = errors.New("flashcard not found")
	ErrExamNotFound     = errors.New("exam attempt not found")
	ErrAlreadySubmitted = errors.New("exam attempt already submitted")
	ErrExamExpired      = errors.New("timed exam deadline expired")
	ErrInvalidTrack     = errors.New("invalid certification track")
	ErrInvalidVariant   = errors.New("invalid exam variant")
)

const timedExamGrace = 30 * time.Second

type QueueItem struct {
	Card             Flashcard      `json:"card"`
	State            CardState      `json:"state"`
	IntervalPreviews map[int]string `json:"interval_previews"`
}

type TrackStudyStats struct {
	Track          string  `json:"track"`
	Total          int     `json:"total"`
	Due            int     `json:"due"`
	Mastered       int     `json:"mastered"`
	MasteryPercent float64 `json:"mastery_percent"`
}

type StudyStats struct {
	TotalCards      int               `json:"total_cards"`
	DueCount        int               `json:"due_count"`
	NewCount        int               `json:"new_count"`
	LearningCount   int               `json:"learning_count"`
	ReviewCount     int               `json:"review_count"`
	RelearningCount int               `json:"relearning_count"`
	ReviewedToday   int               `json:"reviewed_today"`
	MasteryPercent  float64           `json:"mastery_percent"`
	ByTrack         []TrackStudyStats `json:"by_track"`
}

type QueueResponse struct {
	Items []QueueItem `json:"items"`
	Stats StudyStats  `json:"stats"`
}

type ReviewResponse struct {
	Card             CardState      `json:"card"`
	IntervalLabel    string         `json:"interval_label"`
	IntervalPreviews map[int]string `json:"interval_previews"`
	Stats            StudyStats     `json:"stats"`
}

type DomainScore struct {
	Domain  string  `json:"domain"`
	Correct int     `json:"correct"`
	Total   int     `json:"total"`
	Percent float64 `json:"percent"`
}

type StartExamRequest struct {
	Track            string `json:"track"`
	Variant          int    `json:"variant,omitempty"`
	Mode             string `json:"mode"` // timed | practice
	QuestionCount    int    `json:"question_count"`
	TimeLimitMinutes int    `json:"time_limit_minutes"`
}

type ExamAttemptSummary struct {
	ID               string  `json:"id"`
	Track            string  `json:"track"`
	Variant          int     `json:"variant,omitempty"`
	Mode             string  `json:"mode"`
	TimeLimitMinutes int     `json:"time_limit_minutes"`
	Status           string  `json:"status"`
	ScorePercent     float64 `json:"score_percent"`
	CorrectCount     int     `json:"correct_count"`
	TotalCount       int     `json:"total_count"`
	Passed           bool    `json:"passed"`
	PassingPercent   float64 `json:"passing_percent"`
	StartedAt        string  `json:"started_at"`
	SubmittedAt      string  `json:"submitted_at,omitempty"`
}

type ExamDetailResponse struct {
	Attempt         ExamAttemptSummary     `json:"attempt"`
	Questions       []PublicQuestion       `json:"questions,omitempty"`
	GradedQuestions []GradedQuestion       `json:"graded_questions,omitempty"`
	DomainScores    map[string]DomainScore `json:"domain_scores,omitempty"`
}

type TrackExamInfo struct {
	Code           string            `json:"code"`
	Title          string            `json:"title"`
	Level          string            `json:"level"`
	PassingScore   int               `json:"passing_score"`
	PassingPercent float64           `json:"passing_percent"`
	ExamMinutes    int               `json:"exam_minutes"`
	QuestionCount  int               `json:"question_count"`
	CardCount      int               `json:"card_count"`
	Variants       []ExamVariantInfo `json:"variants,omitempty"`
}

type Service struct {
	db *db.Store
}

func NewService(d *db.Store) *Service {
	return &Service{db: d}
}

func (s *Service) loadAllCardStates(ctx context.Context) (map[string]CardState, error) {
	out := make(map[string]CardState)
	if s == nil || s.db == nil {
		return out, nil
	}
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT card_id, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, due_at, last_review_at
		 FROM fsrs_cards`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cs CardState
		if err := rows.Scan(&cs.CardID, &cs.Stability, &cs.Difficulty, &cs.ElapsedDays, &cs.ScheduledDays,
			&cs.Reps, &cs.Lapses, &cs.State, &cs.DueAt, &cs.LastReviewAt); err != nil {
			return nil, err
		}
		out[cs.CardID] = cs
	}
	return out, rows.Err()
}

func (s *Service) countReviewedToday(ctx context.Context, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	y, m, d := now.UTC().Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	dayEnd := time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	var count int
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fsrs_review_logs WHERE reviewed_at >= ? AND reviewed_at < ?`, dayStart, dayEnd).Scan(&count)
	return count, err
}

func (s *Service) computeStats(ctx context.Context, track string, states map[string]CardState, now time.Time) (StudyStats, error) {
	reviewedToday, err := s.countReviewedToday(ctx, now)
	if err != nil {
		return StudyStats{}, err
	}
	byTrackMap := make(map[string]*TrackStudyStats, len(curatedGuides))
	for _, g := range curatedGuides {
		byTrackMap[g.Code] = &TrackStudyStats{Track: g.Code}
	}
	stats := StudyStats{ReviewedToday: reviewedToday}
	nowUTC := now.UTC()
	masteredSelected := 0

	for _, card := range curatedFlashcards {
		ts := byTrackMap[card.Track]
		if ts != nil {
			ts.Total++
		}
		cs, seen := states[card.ID]
		if !seen {
			cs = NewCardState(card.ID, nowUTC)
		}
		isDue := !seen
		if seen {
			if due, err := time.Parse(time.RFC3339, cs.DueAt); err == nil {
				isDue = !due.After(nowUTC)
			}
		}
		isMastered := cs.State == StateReview && cs.Reps >= 2 && cs.Stability >= 2.0
		if ts != nil {
			if isDue {
				ts.Due++
			}
			if isMastered {
				ts.Mastered++
			}
		}
		if track != "" && track != "All" && card.Track != track {
			continue
		}
		stats.TotalCards++
		if isDue {
			stats.DueCount++
		}
		switch cs.State {
		case StateLearning:
			stats.LearningCount++
		case StateReview:
			stats.ReviewCount++
		case StateRelearning:
			stats.RelearningCount++
		default:
			stats.NewCount++
		}
		if isMastered {
			masteredSelected++
		}
	}
	if stats.TotalCards > 0 {
		stats.MasteryPercent = math.Round(float64(masteredSelected)/float64(stats.TotalCards)*1000) / 10
	}
	for _, g := range curatedGuides {
		ts := byTrackMap[g.Code]
		if ts.Total > 0 {
			ts.MasteryPercent = math.Round(float64(ts.Mastered)/float64(ts.Total)*1000) / 10
		}
		stats.ByTrack = append(stats.ByTrack, *ts)
	}
	return stats, nil
}

func (s *Service) GetQueue(ctx context.Context, track string, limit int, now time.Time) (QueueResponse, error) {
	normTrack := NormalizeTrackCode(track)
	if track != "" && track != "All" && !ValidTrack(normTrack) {
		return QueueResponse{}, ErrInvalidTrack
	}
	track = normTrack
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	nowUTC := now.UTC()
	states, err := s.loadAllCardStates(ctx)
	if err != nil {
		return QueueResponse{}, err
	}
	stats, err := s.computeStats(ctx, track, states, nowUTC)
	if err != nil {
		return QueueResponse{}, err
	}
	cards := ListFlashcards(track)
	var items []QueueItem
	for _, card := range cards {
		cs, seen := states[card.ID]
		if !seen {
			cs = NewCardState(card.ID, nowUTC)
		}
		isDue := !seen
		if seen {
			if due, err := time.Parse(time.RFC3339, cs.DueAt); err == nil {
				isDue = !due.After(nowUTC)
			}
		}
		if !isDue {
			continue
		}
		items = append(items, QueueItem{
			Card:             card,
			State:            cs,
			IntervalPreviews: PreviewRatings(cs, nowUTC),
		})
		if len(items) >= limit {
			break
		}
	}
	if items == nil {
		items = []QueueItem{}
	}
	return QueueResponse{Items: items, Stats: stats}, nil
}

func (s *Service) ReviewCard(ctx context.Context, cardID string, rating int, now time.Time) (ReviewResponse, error) {
	if s == nil || s.db == nil {
		return ReviewResponse{}, fmt.Errorf("study store unavailable")
	}
	card, ok := findFlashcard(cardID)
	if !ok {
		return ReviewResponse{}, ErrCardNotFound
	}
	if rating < RatingAgain || rating > RatingEasy {
		return ReviewResponse{}, ErrInvalidRating
	}
	nowUTC := now.UTC()
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return ReviewResponse{}, err
	}
	defer func() { _ = tx.Rollback() }()

	cur := NewCardState(cardID, nowUTC)
	err = tx.QueryRowContext(ctx,
		`SELECT card_id, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, due_at, last_review_at
		 FROM fsrs_cards WHERE card_id=?`, cardID,
	).Scan(&cur.CardID, &cur.Stability, &cur.Difficulty, &cur.ElapsedDays, &cur.ScheduledDays,
		&cur.Reps, &cur.Lapses, &cur.State, &cur.DueAt, &cur.LastReviewAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ReviewResponse{}, err
	}
	stateBefore := cur.State
	next, ivlLabel, err := Schedule(cur, rating, nowUTC)
	if err != nil {
		return ReviewResponse{}, err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO fsrs_cards (card_id, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, due_at, last_review_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(card_id) DO UPDATE SET
		   stability=excluded.stability,
		   difficulty=excluded.difficulty,
		   elapsed_days=excluded.elapsed_days,
		   scheduled_days=excluded.scheduled_days,
		   reps=excluded.reps,
		   lapses=excluded.lapses,
		   state=excluded.state,
		   due_at=excluded.due_at,
		   last_review_at=excluded.last_review_at`,
		next.CardID, next.Stability, next.Difficulty, next.ElapsedDays, next.ScheduledDays,
		next.Reps, next.Lapses, next.State, next.DueAt, next.LastReviewAt,
	)
	if err != nil {
		return ReviewResponse{}, err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO fsrs_review_logs (card_id, rating, state_before, state_after, scheduled_days, reviewed_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		cardID, rating, stateBefore, next.State, next.ScheduledDays, nowUTC.Format(time.RFC3339),
	)
	if err != nil {
		return ReviewResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReviewResponse{}, err
	}

	states, err := s.loadAllCardStates(ctx)
	if err != nil {
		return ReviewResponse{}, err
	}
	stats, err := s.computeStats(ctx, card.Track, states, nowUTC)
	if err != nil {
		return ReviewResponse{}, err
	}
	return ReviewResponse{
		Card:             next,
		IntervalLabel:    ivlLabel,
		IntervalPreviews: PreviewRatings(next, nowUTC),
		Stats:            stats,
	}, nil
}

func (s *Service) ResetProgress(ctx context.Context, track, cardID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("study store unavailable")
	}
	if cardID != "" {
		if _, ok := findFlashcard(cardID); !ok {
			return ErrCardNotFound
		}
		if track != "" && track != "All" && !ValidTrack(track) {
			return ErrInvalidTrack
		}
		tx, err := s.db.DB().BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_cards WHERE card_id=?`, cardID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_review_logs WHERE card_id=?`, cardID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if track != "" && track != "All" {
		if !ValidTrack(track) {
			return ErrInvalidTrack
		}
		tx, err := s.db.DB().BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, c := range ListFlashcards(track) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_cards WHERE card_id=?`, c.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_review_logs WHERE card_id=?`, c.ID); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_cards`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fsrs_review_logs`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ListExamTracks(ctx context.Context) ([]TrackExamInfo, []ExamAttemptSummary, error) {
	tracks := make([]TrackExamInfo, 0, len(curatedGuides))
	for _, g := range curatedGuides {
		tracks = append(tracks, TrackExamInfo{
			Code:           g.Code,
			Title:          g.Title,
			Level:          g.Level,
			PassingScore:   g.PassingScore,
			PassingPercent: g.PassingPercent,
			ExamMinutes:    g.ExamMinutes,
			QuestionCount:  len(questionsForTrack(g.Code)),
			CardCount:      len(ListFlashcards(g.Code)),
			Variants:       variantsForTrack(g.Code),
		})
	}
	attempts, err := s.ListExamAttempts(ctx, 25)
	if err != nil {
		return nil, nil, err
	}
	return tracks, attempts, nil
}

func newExamID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "ex-" + hex.EncodeToString(b[:])
}

func shuffleQuestions(qs []ExamQuestion) {
	for i := len(qs) - 1; i > 0; i-- {
		nBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			continue
		}
		j := int(nBig.Int64())
		qs[i], qs[j] = qs[j], qs[i]
	}
}

func randomPermutation(n int) []int {
	perm := make([]int, n)
	for i := 0; i < n; i++ {
		perm[i] = i
	}
	for i := n - 1; i > 0; i-- {
		nBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			continue
		}
		j := int(nBig.Int64())
		perm[i], perm[j] = perm[j], perm[i]
	}
	return perm
}

func validPerm(perm []int, n int) bool {
	if len(perm) != n {
		return false
	}
	seen := make([]bool, n)
	for _, idx := range perm {
		if idx < 0 || idx >= n || seen[idx] {
			return false
		}
		seen[idx] = true
	}
	return true
}

func applyOptionOrder(q ExamQuestion, perm []int) ([]string, int) {
	n := len(q.Options)
	if !validPerm(perm, n) {
		opts := make([]string, n)
		copy(opts, q.Options)
		return opts, q.CorrectIndex
	}
	opts := make([]string, n)
	correct := q.CorrectIndex
	for dst, src := range perm {
		opts[dst] = q.Options[src]
		if src == q.CorrectIndex {
			correct = dst
		}
	}
	return opts, correct
}

func (s *Service) StartExam(ctx context.Context, req StartExamRequest, now time.Time) (ExamDetailResponse, error) {
	if s == nil || s.db == nil {
		return ExamDetailResponse{}, fmt.Errorf("study store unavailable")
	}
	track := NormalizeTrackCode(req.Track)
	if track == "" {
		track = "All"
	}
	if track != "All" && !ValidTrack(track) {
		return ExamDetailResponse{}, ErrInvalidTrack
	}
	if req.Variant < 0 || req.Variant > 4 {
		return ExamDetailResponse{}, ErrInvalidVariant
	}
	if req.Variant > 0 && track == "All" {
		return ExamDetailResponse{}, ErrInvalidVariant
	}
	mode := req.Mode
	if mode != "practice" {
		mode = "timed"
	}
	pool := questionsForTrackVariant(track, req.Variant)
	if len(pool) == 0 {
		return ExamDetailResponse{}, ErrInvalidVariant
	}
	count := req.QuestionCount
	if count <= 0 {
		count = 12
	}
	if count > len(pool) {
		count = len(pool)
	}
	mins := req.TimeLimitMinutes
	if mins <= 0 {
		mins = 20
	}
	if mins < 5 {
		mins = 5
	}
	if mins > 240 {
		mins = 240
	}
	shuffleQuestions(pool)
	selected := pool[:count]
	qids := make([]string, count)
	optionOrders := make(map[string][]int, count)
	pub := make([]PublicQuestion, count)
	for i, q := range selected {
		qids[i] = q.ID
		perm := randomPermutation(len(q.Options))
		optionOrders[q.ID] = perm
		opts, _ := applyOptionOrder(q, perm)
		pq := q.ToPublic()
		pq.Options = opts
		pub[i] = pq
	}
	qidsJSON, _ := json.Marshal(qids)
	ordersJSON, _ := json.Marshal(optionOrders)
	nowStr := now.UTC().Format(time.RFC3339)
	id := newExamID()
	_, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO exam_attempts (id, track, variant, mode, time_limit_minutes, question_ids_json, option_orders_json, answers_json, status, total_count, started_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, '{}', 'in_progress', ?, ?)`,
		id, track, req.Variant, mode, mins, string(qidsJSON), string(ordersJSON), count, nowStr,
	)
	if err != nil {
		return ExamDetailResponse{}, err
	}
	return ExamDetailResponse{
		Attempt: ExamAttemptSummary{
			ID:               id,
			Track:            track,
			Variant:          req.Variant,
			Mode:             mode,
			TimeLimitMinutes: mins,
			Status:           "in_progress",
			TotalCount:       count,
			PassingPercent:   PassingPercentForTrack(track),
			StartedAt:        nowStr,
		},
		Questions: pub,
	}, nil
}

func (s *Service) GetExam(ctx context.Context, id string) (ExamDetailResponse, error) {
	if s == nil || s.db == nil {
		return ExamDetailResponse{}, fmt.Errorf("study store unavailable")
	}
	var att ExamAttemptSummary
	var qidsJSON, ordersJSON, answersJSON, domainJSON string
	var passedInt int
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT id, track, variant, mode, time_limit_minutes, question_ids_json, option_orders_json, answers_json, status, score_percent, correct_count, total_count, passed, domain_scores_json, started_at, submitted_at
		 FROM exam_attempts WHERE id=?`, id,
	).Scan(&att.ID, &att.Track, &att.Variant, &att.Mode, &att.TimeLimitMinutes, &qidsJSON, &ordersJSON, &answersJSON, &att.Status,
		&att.ScorePercent, &att.CorrectCount, &att.TotalCount, &passedInt, &domainJSON, &att.StartedAt, &att.SubmittedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ExamDetailResponse{}, ErrExamNotFound
	}
	if err != nil {
		return ExamDetailResponse{}, err
	}
	att.Track = NormalizeTrackCode(att.Track)
	att.Passed = passedInt == 1
	att.PassingPercent = PassingPercentForTrack(att.Track)

	var qids []string
	if err := json.Unmarshal([]byte(qidsJSON), &qids); err != nil {
		return ExamDetailResponse{}, fmt.Errorf("corrupt question_ids_json: %w", err)
	}
	optionOrders := map[string][]int{}
	if ordersJSON != "" && ordersJSON != "{}" {
		_ = json.Unmarshal([]byte(ordersJSON), &optionOrders)
	}

	if att.Status != "submitted" {
		pub := make([]PublicQuestion, 0, len(qids))
		for _, qid := range qids {
			if q, ok := questionByID(qid); ok {
				opts, _ := applyOptionOrder(q, optionOrders[qid])
				pq := q.ToPublic()
				pq.Options = opts
				pub = append(pub, pq)
			}
		}
		return ExamDetailResponse{Attempt: att, Questions: pub}, nil
	}

	var answers map[string]int
	if err := json.Unmarshal([]byte(answersJSON), &answers); err != nil {
		return ExamDetailResponse{}, fmt.Errorf("corrupt answers_json: %w", err)
	}
	var domainScores map[string]DomainScore
	if err := json.Unmarshal([]byte(domainJSON), &domainScores); err != nil {
		return ExamDetailResponse{}, fmt.Errorf("corrupt domain_scores_json: %w", err)
	}
	graded := buildGradedQuestions(qids, answers, optionOrders)
	return ExamDetailResponse{
		Attempt:         att,
		GradedQuestions: graded,
		DomainScores:    domainScores,
	}, nil
}

func buildGradedQuestions(qids []string, answers map[string]int, optionOrders map[string][]int) []GradedQuestion {
	out := make([]GradedQuestion, 0, len(qids))
	for _, qid := range qids {
		q, ok := questionByID(qid)
		if !ok {
			continue
		}
		opts, correctIdx := applyOptionOrder(q, optionOrders[qid])
		var ua *int
		isCorrect := false
		if v, answered := answers[qid]; answered && v >= 0 && v < len(opts) {
			vc := v
			ua = &vc
			isCorrect = v == correctIdx
		}
		out = append(out, GradedQuestion{
			ID:                q.ID,
			Track:             q.Track,
			Domain:            q.Domain,
			Stem:              q.Stem,
			Options:           opts,
			UserAnswer:        ua,
			CorrectIndex:      correctIdx,
			IsCorrect:         isCorrect,
			Explanation:       q.Explanation,
			RelatedScenarioID: q.RelatedScenarioID,
		})
	}
	return out
}

func (s *Service) SubmitExam(ctx context.Context, id string, answers map[string]int, now time.Time) (ExamDetailResponse, error) {
	if s == nil || s.db == nil {
		return ExamDetailResponse{}, fmt.Errorf("study store unavailable")
	}
	if answers == nil {
		answers = map[string]int{}
	}
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return ExamDetailResponse{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var att ExamAttemptSummary
	var qidsJSON, ordersJSON string
	err = tx.QueryRowContext(ctx,
		`SELECT id, track, variant, mode, time_limit_minutes, question_ids_json, option_orders_json, status, total_count, started_at
		 FROM exam_attempts WHERE id=?`, id,
	).Scan(&att.ID, &att.Track, &att.Variant, &att.Mode, &att.TimeLimitMinutes, &qidsJSON, &ordersJSON, &att.Status, &att.TotalCount, &att.StartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ExamDetailResponse{}, ErrExamNotFound
	}
	if err != nil {
		return ExamDetailResponse{}, err
	}
	att.Track = NormalizeTrackCode(att.Track)
	if att.Status == "submitted" {
		return ExamDetailResponse{}, ErrAlreadySubmitted
	}
	if att.Mode == "timed" {
		if started, pErr := time.Parse(time.RFC3339, att.StartedAt); pErr == nil {
			deadline := started.Add(time.Duration(att.TimeLimitMinutes)*time.Minute + timedExamGrace)
			if now.UTC().After(deadline) {
				return ExamDetailResponse{}, ErrExamExpired
			}
		}
	}

	var qids []string
	if err := json.Unmarshal([]byte(qidsJSON), &qids); err != nil {
		return ExamDetailResponse{}, fmt.Errorf("corrupt question_ids_json: %w", err)
	}
	optionOrders := map[string][]int{}
	if ordersJSON != "" && ordersJSON != "{}" {
		_ = json.Unmarshal([]byte(ordersJSON), &optionOrders)
	}
	sanitized := make(map[string]int, len(qids))
	for _, qid := range qids {
		q, ok := questionByID(qid)
		if !ok {
			continue
		}
		if v, exists := answers[qid]; exists && v >= 0 && v < len(q.Options) {
			sanitized[qid] = v
		}
	}
	graded := buildGradedQuestions(qids, sanitized, optionOrders)
	correct := 0
	domAgg := map[string]*DomainScore{}
	for _, gq := range graded {
		ds, ok := domAgg[gq.Domain]
		if !ok {
			ds = &DomainScore{Domain: gq.Domain}
			domAgg[gq.Domain] = ds
		}
		ds.Total++
		if gq.IsCorrect {
			correct++
			ds.Correct++
		}
	}
	domainScores := make(map[string]DomainScore, len(domAgg))
	for dom, ds := range domAgg {
		if ds.Total > 0 {
			ds.Percent = math.Round(float64(ds.Correct)/float64(ds.Total)*1000) / 10
		}
		domainScores[dom] = *ds
	}
	total := len(graded)
	score := 0.0
	if total > 0 {
		score = math.Round(float64(correct)/float64(total)*1000) / 10
	}
	threshold := PassingPercentForTrack(att.Track)
	passed := score >= threshold
	passedInt := 0
	if passed {
		passedInt = 1
	}
	nowStr := now.UTC().Format(time.RFC3339)
	ansJSON, _ := json.Marshal(sanitized)
	domJSON, _ := json.Marshal(domainScores)
	res, err := tx.ExecContext(ctx,
		`UPDATE exam_attempts
		 SET answers_json=?, status='submitted', score_percent=?, correct_count=?, total_count=?, passed=?, domain_scores_json=?, submitted_at=?
		 WHERE id=? AND status='in_progress'`,
		string(ansJSON), score, correct, total, passedInt, string(domJSON), nowStr, id,
	)
	if err != nil {
		return ExamDetailResponse{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ExamDetailResponse{}, ErrAlreadySubmitted
	}
	if err := tx.Commit(); err != nil {
		return ExamDetailResponse{}, err
	}

	att.Status = "submitted"
	att.ScorePercent = score
	att.CorrectCount = correct
	att.TotalCount = total
	att.Passed = passed
	att.PassingPercent = threshold
	att.SubmittedAt = nowStr
	return ExamDetailResponse{
		Attempt:         att,
		GradedQuestions: graded,
		DomainScores:    domainScores,
	}, nil
}

func (s *Service) ListExamAttempts(ctx context.Context, limit int) ([]ExamAttemptSummary, error) {
	if s == nil || s.db == nil {
		return []ExamAttemptSummary{}, nil
	}
	if limit <= 0 {
		limit = 25
	} else if limit > 100 {
		limit = 100
	}
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT id, track, variant, mode, time_limit_minutes, status, score_percent, correct_count, total_count, passed, started_at, submitted_at
		 FROM exam_attempts ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExamAttemptSummary{}
	for rows.Next() {
		var a ExamAttemptSummary
		var passedInt int
		if err := rows.Scan(&a.ID, &a.Track, &a.Variant, &a.Mode, &a.TimeLimitMinutes, &a.Status,
			&a.ScorePercent, &a.CorrectCount, &a.TotalCount, &passedInt, &a.StartedAt, &a.SubmittedAt); err != nil {
			return nil, err
		}
		a.Track = NormalizeTrackCode(a.Track)
		a.Passed = passedInt == 1
		a.PassingPercent = PassingPercentForTrack(a.Track)
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	return out, rows.Err()
}
