package study

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// RegisterRoutes mounts the M15 Study Guides, FSRS Spaced Repetition, and Exam Simulator endpoints.
func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	if s == nil {
		return
	}
	mux.HandleFunc("GET /api/arena/study/guides", func(w http.ResponseWriter, r *http.Request) {
		track := r.URL.Query().Get("track")
		if track != "" && track != "All" && !ValidTrack(track) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrInvalidTrack.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"guides": ListGuides(track)})
	})

	mux.HandleFunc("GET /api/arena/study/queue", func(w http.ResponseWriter, r *http.Request) {
		track := r.URL.Query().Get("track")
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				limit = n
			}
		}
		resp, err := s.GetQueue(r.Context(), track, limit, time.Now().UTC())
		if errors.Is(err, ErrInvalidTrack) || errors.Is(err, ErrInvalidVariant) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("POST /api/arena/study/review", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CardID string `json:"card_id"`
			Rating int    `json:"rating"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		resp, err := s.ReviewCard(r.Context(), req.CardID, req.Rating, time.Now().UTC())
		if errors.Is(err, ErrCardNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrInvalidRating) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("POST /api/arena/study/reset", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Track  string `json:"track,omitempty"`
			CardID string `json:"card_id,omitempty"`
		}
		if r.Body != nil {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid reset payload: " + err.Error()})
				return
			}
		}
		if err := s.ResetProgress(r.Context(), req.Track, req.CardID); err != nil {
			switch {
			case errors.Is(err, ErrCardNotFound):
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			case errors.Is(err, ErrInvalidTrack):
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			default:
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	})

	mux.HandleFunc("GET /api/arena/exams/tracks", func(w http.ResponseWriter, r *http.Request) {
		tracks, attempts, err := s.ListExamTracks(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tracks": tracks, "attempts": attempts})
	})

	mux.HandleFunc("POST /api/arena/exams/start", func(w http.ResponseWriter, r *http.Request) {
		var req StartExamRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		resp, err := s.StartExam(r.Context(), req, time.Now().UTC())
		if errors.Is(err, ErrInvalidTrack) || errors.Is(err, ErrInvalidVariant) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, resp)
	})

	mux.HandleFunc("GET /api/arena/exams/{id}", func(w http.ResponseWriter, r *http.Request) {
		resp, err := s.GetExam(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrExamNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("POST /api/arena/exams/{id}/submit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Answers map[string]int `json:"answers"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		resp, err := s.SubmitExam(r.Context(), r.PathValue("id"), req.Answers, time.Now().UTC())
		if errors.Is(err, ErrExamNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrAlreadySubmitted) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrExamExpired) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
}
