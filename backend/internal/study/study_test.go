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
	if len(qs) != 288 {
		t.Fatalf("expected 288 exam questions (6 tracks x 4 variants x 12), got %d", len(qs))
	}

	// Collect all scenario IDs from scenarios/*/*.yaml (requires M15/M16 scenarios present).
	scenRoot := filepath.Join("..", "..", "..", "scenarios")
	known := map[string]bool{}
	_ = filepath.WalkDir(scenRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
			return nil
		}
		known[strings.TrimSuffix(d.Name(), ".yaml")] = true
		return nil
	})
	if len(known) < 80 {
		t.Skipf("skipping full M16 scenario ref check (found %d)", len(known))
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

	// Start 6-question SCS-C03 exam via HTTP.
	body := `{"track":"SCS-C03","mode":"timed","question_count":6,"time_limit_minutes":10}`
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

	// Answer all questions correctly by locating each canonical correct option text inside shuffled options.
	answers := map[string]int{}
	for _, pq := range started.Questions {
		q, _ := questionByID(pq.ID)
		wantText := q.Options[q.CorrectIndex]
		for idx, opt := range pq.Options {
			if opt == wantText {
				answers[pq.ID] = idx
				break
			}
		}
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

func TestRemediationGuardsAndShuffledAnswers(t *testing.T) {
	// 1. Per-attempt crypto/rand option shuffling spreads correct answers across A/B/C/D (not deterministic).
	st, _ := openTestDB(t)
	svc := NewService(st)
	ctx := context.Background()
	dist := [4]int{}
	for i := 0; i < 6; i++ {
		ex, err := svc.StartExam(ctx, StartExamRequest{Track: "All", Mode: "practice", QuestionCount: 48}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		for _, pq := range ex.Questions {
			q, _ := questionByID(pq.ID)
			wantText := q.Options[q.CorrectIndex]
			for idx, opt := range pq.Options {
				if opt == wantText {
					dist[idx]++
					break
				}
			}
		}
	}
	for _, c := range dist {
		if c == 0 {
			t.Fatalf("expected shuffled correct answers across all A-D positions, got %v", dist)
		}
	}

	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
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

func tokenizeStem(s string) map[string]bool {
	stopwords := map[string]bool{
		"the": true, "and": true, "for": true, "that": true, "with": true, "from": true, "this": true,
		"are": true, "but": true, "not": true, "have": true, "has": true, "into": true, "via": true,
		"which": true, "what": true, "when": true, "how": true, "why": true, "should": true, "must": true,
		"can": true, "only": true, "all": true, "both": true, "each": true, "one": true, "two": true,
		"your": true, "their": true, "you": true, "use": true, "uses": true, "using": true, "aws": true,
		"amazon": true, "needs": true, "need": true, "want": true, "wants": true, "without": true,
		"service": true, "team": true, "company": true, "enterprise": true, "application": true,
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	out := map[string]bool{}
	for _, tok := range strings.Fields(b.String()) {
		if len(tok) > 2 && !stopwords[tok] {
			out[tok] = true
		}
	}
	return out
}

func jaccardSim(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}

func TestExamVariantsDisjointUniqueAndBalanced(t *testing.T) {
	all := questionsForTrack("All")
	if len(all) != 288 {
		t.Fatalf("expected 288 questions, got %d", len(all))
	}

	seenIDs := map[string]bool{}
	seenStems := map[string]string{}
	tracks := []string{"SAA-C03", "SOA-C03", "DVA-C03", "SAP-C03", "SCS-C03", "ANS-C01"}
	tokenSets := make([]map[string]bool, len(all))

	for i, q := range all {
		if seenIDs[q.ID] {
			t.Fatalf("duplicate question ID: %s", q.ID)
		}
		seenIDs[q.ID] = true

		normStem := strings.ToLower(strings.TrimSpace(q.Stem))
		if prevID, dup := seenStems[normStem]; dup {
			t.Fatalf("duplicate exact stem between %s and %s", prevID, q.ID)
		}
		seenStems[normStem] = q.ID

		seenOpts := map[string]bool{}
		for _, opt := range q.Options {
			no := strings.ToLower(strings.TrimSpace(opt))
			if seenOpts[no] {
				t.Fatalf("question %s has duplicate option %q", q.ID, opt)
			}
			seenOpts[no] = true
		}
		tokenSets[i] = tokenizeStem(q.Stem)
	}

	// Near-duplicate check across all 288 questions.
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			sim := jaccardSim(tokenSets[i], tokenSets[j])
			if sim >= 0.70 {
				t.Errorf("near-duplicate stems (Jaccard=%.2f): %s (%q) vs %s (%q)", sim, all[i].ID, all[i].Stem, all[j].ID, all[j].Stem)
			}
		}
	}

	// Verify 4 variants x 12 questions per track with zero overlap and zero LLM artifacts.
	for _, q := range all {
		if strings.Contains(q.Stem, "Wait —") || strings.Contains(q.Explanation, "Wait —") {
			t.Errorf("question %s contains conversational LLM artifact", q.ID)
		}
	}
	for _, tr := range tracks {
		vars := variantsForTrack(tr)
		if len(vars) != 4 {
			t.Fatalf("track %s expected 4 variants, got %d", tr, len(vars))
		}
		usedInTrack := map[string]int{}
		for v := 1; v <= 4; v++ {
			qs := questionsForTrackVariant(tr, v)
			if len(qs) != 12 {
				t.Fatalf("track %s variant %d expected 12 questions, got %d", tr, v, len(qs))
			}
			for _, q := range qs {
				if prevV, exists := usedInTrack[q.ID]; exists {
					t.Fatalf("question %s appears in both variant %d and %d of %s", q.ID, prevV, v, tr)
				}
				usedInTrack[q.ID] = v
			}
		}
	}

	// Verify legacy track aliases normalize seamlessly.
	for old, want := range map[string]string{"SOA-C02": "SOA-C03", "DVA-C02": "DVA-C03", "SAP-C02": "SAP-C03", "SCS-C02": "SCS-C03"} {
		if got := NormalizeTrackCode(old); got != want {
			t.Fatalf("NormalizeTrackCode(%q)=%q want %q", old, got, want)
		}
		if !ValidTrack(old) {
			t.Fatalf("expected legacy alias %q accepted by ValidTrack", old)
		}
		if g := ListGuides(old); len(g) != 1 || g[0].Code != want {
			t.Fatalf("ListGuides(%q) expected %s, got %+v", old, want, g)
		}
	}

	// HTTP end-to-end check: starting variants 1..4 returns disjoint 12-Q sets and persists variant.
	st, _ := openTestDB(t)
	svc := NewService(st)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)

	seenAcrossVars := map[string]bool{}
	for v := 1; v <= 4; v++ {
		body := `{"track":"SAA-C03","variant":` + string(rune('0'+v)) + `,"mode":"timed","question_count":12,"time_limit_minutes":15}`
		req := httptest.NewRequest(http.MethodPost, "/api/arena/exams/start", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("variant %d start status=%d body=%s", v, rec.Code, rec.Body.String())
		}
		var resp ExamDetailResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Attempt.Variant != v || len(resp.Questions) != 12 {
			t.Fatalf("variant %d got attempt.variant=%d questions=%d", v, resp.Attempt.Variant, len(resp.Questions))
		}
		for _, q := range resp.Questions {
			if seenAcrossVars[q.ID] {
				t.Fatalf("HTTP variant %d overlapped question %s", v, q.ID)
			}
			seenAcrossVars[q.ID] = true
		}
	}
	if len(seenAcrossVars) != 48 {
		t.Fatalf("expected 48 unique SAA-C03 questions across 4 variants, got %d", len(seenAcrossVars))
	}

	// Per-attempt option shuffling: repeated attempts produce different option orderings,
	// and grading matches the shuffled option text returned to the learner.
	a1, err := svc.StartExam(context.Background(), StartExamRequest{Track: "SAA-C03", Variant: 1, Mode: "practice", QuestionCount: 12}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	a1Map := map[string][]string{}
	for _, pq := range a1.Questions {
		a1Map[pq.ID] = pq.Options
	}
	diffSeen := false
	for attempt := 0; attempt < 4 && !diffSeen; attempt++ {
		a2, err := svc.StartExam(context.Background(), StartExamRequest{Track: "SAA-C03", Variant: 1, Mode: "practice", QuestionCount: 12}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		for _, pq := range a2.Questions {
			orig := a1Map[pq.ID]
			for idx := range pq.Options {
				if pq.Options[idx] != orig[idx] {
					diffSeen = true
					break
				}
			}
			if diffSeen {
				break
			}
		}
	}
	if !diffSeen {
		t.Fatal("expected per-attempt option shuffling across repeated exam attempts")
	}
	// Reloading in-progress attempt preserves exact shuffled option order, and submitting canonical answer scores 100%.
	reloaded, err := svc.GetExam(context.Background(), a1.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]int{}
	for i, pq := range reloaded.Questions {
		origOpts := a1.Questions[i].Options
		for j := range pq.Options {
			if pq.Options[j] != origOpts[j] {
				t.Fatalf("GetExam changed option order for %s", pq.ID)
			}
		}
		canonical, _ := questionByID(pq.ID)
		wantText := canonical.Options[canonical.CorrectIndex]
		for j, opt := range pq.Options {
			if opt == wantText {
				answers[pq.ID] = j
			}
		}
	}
	submitted, err := svc.SubmitExam(context.Background(), a1.Attempt.ID, answers, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if submitted.Attempt.CorrectCount != 12 || submitted.Attempt.ScorePercent != 100 {
		t.Fatalf("expected 12/12 (100%%) grading shuffled options, got %d/%d (%.1f%%)", submitted.Attempt.CorrectCount, submitted.Attempt.TotalCount, submitted.Attempt.ScorePercent)
	}

	// Invalid variant guards.
	for _, bad := range []string{
		`{"track":"SAA-C03","variant":5,"mode":"timed","question_count":6,"time_limit_minutes":10}`,
		`{"track":"All","variant":1,"mode":"timed","question_count":6,"time_limit_minutes":10}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/arena/exams/start", bytes.NewBufferString(bad))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d body=%s", bad, rec.Code, rec.Body.String())
		}
	}
}
