package study

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func openTestDB(t *testing.T) (*db.Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "study.db")
	st, err := db.Open(p)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, p
}

func TestCuratedContentCountsAndScenarioReferences(t *testing.T) {
	guides := ListGuides("")
	if len(guides) != 6 {
		t.Fatalf("expected 6 track guides, got %d", len(guides))
	}
	cards := ListFlashcards("")
	if len(cards) != 72 {
		t.Fatalf("expected 72 flashcards, got %d", len(cards))
	}
	qs := questionsForTrack("All")
	if len(qs) != 72 {
		t.Fatalf("expected 72 exam questions, got %d", len(qs))
	}

	// Collect all scenario IDs from scenarios/*/*.yaml (requires M15 scenarios present).
	scenRoot := filepath.Join("..", "..", "..", "scenarios")
	known := map[string]bool{}
	_ = filepath.WalkDir(scenRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
			return nil
		}
		known[strings.TrimSuffix(d.Name(), ".yaml")] = true
		return nil
	})
	if len(known) < 60 {
		t.Skipf("skipping full M15 scenario ref check until M15 scenarios are created (found %d)", len(known))
	}

	for _, g := range guides {
		for _, ch := range g.Chapters {
			for _, id := range ch.RelatedScenarioIDs {
				if !known[id] {
					t.Errorf("guide %s chapter %s references unknown scenario %q", g.Code, ch.ID, id)
				}
			}
		}
	}
	for _, c := range cards {
		if c.RelatedScenarioID != "" && !known[c.RelatedScenarioID] {
			t.Errorf("flashcard %s references unknown scenario %q", c.ID, c.RelatedScenarioID)
		}
	}
	for _, q := range qs {
		if len(q.Options) != 4 || q.CorrectIndex < 0 || q.CorrectIndex > 3 {
			t.Errorf("question %s invalid options/correct_index", q.ID)
		}
		if q.RelatedScenarioID != "" && !known[q.RelatedScenarioID] {
			t.Errorf("question %s references unknown scenario %q", q.ID, q.RelatedScenarioID)
		}
	}
}

func TestFSRSQueueReviewPersistenceAndReset(t *testing.T) {
	st, dbPath := openTestDB(t)
	svc := NewService(st)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	q, err := svc.GetQueue(ctx, "SAA-C03", 50, now)
	if err != nil {
		t.Fatalf("GetQueue: %v", err)
	}
	if len(q.Items) != 12 || q.Stats.DueCount != 12 {
		t.Fatalf("expected 12 due SAA-C03 cards, got items=%d due=%d", len(q.Items), q.Stats.DueCount)
	}
	rev, err := svc.ReviewCard(ctx, "fc-saa-01", RatingGood, now)
	if err != nil {
		t.Fatalf("ReviewCard: %v", err)
	}
	if rev.Card.Reps != 1 || rev.Card.State != StateReview || rev.Stats.DueCount != 11 || rev.Stats.ReviewedToday != 1 {
		t.Fatalf("unexpected review result: card=%+v stats=%+v", rev.Card, rev.Stats)
	}

	// Reopen DB to verify SQLite persistence.
	st2, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer st2.Close()
	svc2 := NewService(st2)
	q2, err := svc2.GetQueue(ctx, "SAA-C03", 50, now)
	if err != nil {
		t.Fatal(err)
	}
	if q2.Stats.DueCount != 11 || q2.Stats.ReviewedToday != 1 {
		t.Fatalf("expected persisted due=11 reviewedToday=1, got %+v", q2.Stats)
	}

	if err := svc2.ResetProgress(ctx, "SAA-C03", ""); err != nil {
		t.Fatal(err)
	}
	q3, _ := svc2.GetQueue(ctx, "SAA-C03", 50, now)
	if q3.Stats.DueCount != 12 {
		t.Fatalf("expected due=12 after reset, got %d", q3.Stats.DueCount)
	}
}

func TestExamSimulatorAntiCheatGradingAndHTTP(t *testing.T) {
	st, _ := openTestDB(t)
	svc := NewService(st)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)

	// Start 6-question SCS-C02 exam via HTTP.
	body := `{"track":"SCS-C02","mode":"timed","question_count":6,"time_limit_minutes":10}`
	req := httptest.NewRequest(http.MethodPost, "/api/arena/exams/start", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}
	rawStart := rec.Body.String()
	if strings.Contains(rawStart, "correct_index") || strings.Contains(rawStart, "explanation") {
		t.Fatalf("anti-cheat violation: start response leaked answer key: %s", rawStart)
	}
	var started ExamDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if len(started.Questions) != 6 {
		t.Fatalf("expected 6 questions, got %d", len(started.Questions))
	}

	// GET while in_progress must also omit answer key.
	getReq := httptest.NewRequest(http.MethodGet, "/api/arena/exams/"+started.Attempt.ID, nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if strings.Contains(getRec.Body.String(), "correct_index") || strings.Contains(getRec.Body.String(), "explanation") {
		t.Fatalf("anti-cheat violation: in-progress GET leaked answer key")
	}

	// Answer all questions correctly using canonical map.
	answers := map[string]int{}
	for _, pq := range started.Questions {
		q, _ := questionByID(pq.ID)
		answers[pq.ID] = q.CorrectIndex
	}
	subJSON, _ := json.Marshal(map[string]any{"answers": answers})
	subReq := httptest.NewRequest(http.MethodPost, "/api/arena/exams/"+started.Attempt.ID+"/submit", bytes.NewReader(subJSON))
	subRec := httptest.NewRecorder()
	mux.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status=%d body=%s", subRec.Code, subRec.Body.String())
	}
	var graded ExamDetailResponse
	if err := json.Unmarshal(subRec.Body.Bytes(), &graded); err != nil {
		t.Fatal(err)
	}
	if graded.Attempt.ScorePercent != 100 || !graded.Attempt.Passed || graded.Attempt.CorrectCount != 6 {
		t.Fatalf("unexpected graded attempt: %+v", graded.Attempt)
	}
	if len(graded.DomainScores) == 0 || len(graded.GradedQuestions) != 6 {
		t.Fatalf("expected domain scores and 6 graded questions")
	}

	// Double submit must return 409 Conflict.
	dupReq := httptest.NewRequest(http.MethodPost, "/api/arena/exams/"+started.Attempt.ID+"/submit", bytes.NewReader(subJSON))
	dupRec := httptest.NewRecorder()
	mux.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate submit, got %d", dupRec.Code)
	}

	// GET after submit returns full review.
	revReq := httptest.NewRequest(http.MethodGet, "/api/arena/exams/"+started.Attempt.ID, nil)
	revRec := httptest.NewRecorder()
	mux.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK || !strings.Contains(revRec.Body.String(), "explanation") {
		t.Fatalf("expected graded review after submit, status=%d", revRec.Code)
	}
}

func TestRemediationGuardsAndBalancedAnswers(t *testing.T) {
	// 1. Answer distribution is evenly balanced across A/B/C/D (18 each across 72 Qs).
	dist := [4]int{}
	for _, q := range questionsForTrack("All") {
		dist[q.CorrectIndex]++
	}
	if dist != [4]int{18, 18, 18, 18} {
		t.Fatalf("expected balanced A-D distribution [18 18 18 18], got %v", dist)
	}

	st, _ := openTestDB(t)
	svc := NewService(st)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// 2. Review a card, verify malformed JSON on /reset returns 400 and does NOT wipe progress.
	if _, err := svc.ReviewCard(ctx, "fc-saa-01", RatingGood, now); err != nil {
		t.Fatal(err)
	}
	badReset := httptest.NewRequest(http.MethodPost, "/api/arena/study/reset", bytes.NewBufferString(`{"track":"SAA-C03"`))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReset)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed reset JSON, got %d", badRec.Code)
	}
	qAfterBad, _ := svc.GetQueue(ctx, "SAA-C03", 50, now)
	if qAfterBad.Stats.DueCount != 11 || qAfterBad.Stats.ReviewedToday != 1 {
		t.Fatalf("malformed reset wiped progress: %+v", qAfterBad.Stats)
	}

	// 3. Valid reset also clears fsrs_review_logs so reviewed_today returns to 0.
	if err := svc.ResetProgress(ctx, "SAA-C03", ""); err != nil {
		t.Fatal(err)
	}
	qAfterReset, _ := svc.GetQueue(ctx, "SAA-C03", 50, now)
	if qAfterReset.Stats.DueCount != 12 || qAfterReset.Stats.ReviewedToday != 0 {
		t.Fatalf("expected due=12 reviewed_today=0 after reset, got %+v", qAfterReset.Stats)
	}

	// 4. Timed exam deadline enforced server-side.
	ex, err := svc.StartExam(ctx, StartExamRequest{Track: "SAA-C03", Mode: "timed", QuestionCount: 6, TimeLimitMinutes: 5}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SubmitExam(ctx, ex.Attempt.ID, map[string]int{}, now.Add(6*time.Minute)); err != ErrExamExpired {
		t.Fatalf("expected ErrExamExpired past deadline, got %v", err)
	}
}
