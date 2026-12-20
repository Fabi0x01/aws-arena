package bff

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	preferencesScopeDefault = "default"
	maxPreferencesBodyBytes = 65536
)

// HomeWidgetLayout represents a widget's persisted size and order on Console Home.
type HomeWidgetLayout struct {
	ID         string `json:"id"`
	ColumnSpan int    `json:"columnSpan"`
	RowSpan    int    `json:"rowSpan"`
}

// ConsolePreferences holds global user/account console UI preferences persisted in SQLite.
type ConsolePreferences struct {
	ThemeMode        string             `json:"theme_mode"`
	DensityMode      string             `json:"density_mode"`
	Favorites        []string           `json:"favorites"`
	FavoritesDisplay string             `json:"favorites_display"`
	FavoritesSize    string             `json:"favorites_size"`
	RecentlyVisited  []string           `json:"recently_visited"`
	AccountColors    map[string]string  `json:"account_colors"`
	HomeLayout       []HomeWidgetLayout `json:"home_layout"`
	HiddenRegions    []string           `json:"hidden_regions"`
	DefaultRegion    string             `json:"default_region"`
	RoleHistory      []json.RawMessage  `json:"role_history"`
}

var (
	validThemeModes        = map[string]bool{"light": true, "dark": true, "system": true}
	validDensityModes      = map[string]bool{"comfortable": true, "compact": true}
	validFavoritesDisplays = map[string]bool{"icon-and-text": true, "icon-only": true}
	validFavoritesSizes    = map[string]bool{"small": true, "large": true}
	validAccountColors     = map[string]bool{
		"none":       true,
		"pink":       true,
		"purple":     true,
		"dark-blue":  true,
		"light-blue": true,
		"teal":       true,
		"green":      true,
		"yellow":     true,
		"orange":     true,
		"red":        true,
	}
)

func defaultConsolePreferences() ConsolePreferences {
	return ConsolePreferences{
		ThemeMode:        "light",
		DensityMode:      "comfortable",
		Favorites:        []string{"iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"},
		FavoritesDisplay: "icon-and-text",
		FavoritesSize:    "small",
		RecentlyVisited:  []string{"ec2", "vpc", "iam", "s3"},
		AccountColors:    map[string]string{"111111111111": "teal"},
		HomeLayout: []HomeWidgetLayout{
			{ID: "recently-visited", ColumnSpan: 2, RowSpan: 3},
			{ID: "aws-health", ColumnSpan: 2, RowSpan: 3},
			{ID: "cost-and-usage", ColumnSpan: 2, RowSpan: 3},
			{ID: "security", ColumnSpan: 2, RowSpan: 3},
			{ID: "resource-summary", ColumnSpan: 2, RowSpan: 3},
			{ID: "explore-aws", ColumnSpan: 2, RowSpan: 3},
		},
		HiddenRegions:    []string{},
		DefaultRegion:    "us-east-1",
		RoleHistory:      []json.RawMessage{},
	}
}

func (p *ConsolePreferences) normalize() {
	if p.Favorites == nil {
		p.Favorites = []string{}
	}
	if p.RecentlyVisited == nil {
		p.RecentlyVisited = []string{}
	}
	if p.AccountColors == nil {
		p.AccountColors = map[string]string{}
	}
	if p.HomeLayout == nil {
		p.HomeLayout = []HomeWidgetLayout{}
	}
	if p.HiddenRegions == nil {
		p.HiddenRegions = []string{}
	}
	if p.RoleHistory == nil {
		p.RoleHistory = []json.RawMessage{}
	}
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func loadConsolePreferencesFrom(ctx context.Context, q queryRower) (ConsolePreferences, error) {
	prefs := defaultConsolePreferences()
	var raw string
	err := q.QueryRowContext(
		ctx,
		`SELECT data_json FROM console_preferences WHERE scope = ?`,
		preferencesScopeDefault,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return prefs, nil
	}
	if err != nil {
		return prefs, err
	}
	if err := json.Unmarshal([]byte(raw), &prefs); err != nil {
		return defaultConsolePreferences(), nil
	}
	prefs.normalize()
	return prefs, nil
}

func saveConsolePreferencesTo(ctx context.Context, ex execer, prefs ConsolePreferences) error {
	prefs.normalize()
	raw, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	_, err = ex.ExecContext(
		ctx,
		`INSERT INTO console_preferences (scope, data_json, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(scope) DO UPDATE SET data_json = excluded.data_json, updated_at = excluded.updated_at`,
		preferencesScopeDefault,
		string(raw),
		time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (h *Handler) loadConsolePreferences(ctx context.Context) (ConsolePreferences, error) {
	if h.deps.Store == nil {
		return defaultConsolePreferences(), nil
	}
	return loadConsolePreferencesFrom(ctx, h.deps.Store.ReadDB())
}

func validateRoleHistory(list []json.RawMessage) ([]json.RawMessage, error) {
	const maxRoleHistoryEntries = 20
	if list == nil {
		return []json.RawMessage{}, nil
	}
	out := make([]json.RawMessage, 0, len(list))
	for _, item := range list {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(item, &obj); err != nil || obj == nil {
			return nil, errors.New("invalid role_history entry; each item must be a JSON object")
		}
		rawARN, ok := obj["role_arn"]
		if !ok {
			return nil, errors.New("invalid role_history entry; role_arn is required")
		}
		var roleARN string
		if err := json.Unmarshal(rawARN, &roleARN); err != nil || strings.TrimSpace(roleARN) == "" {
			return nil, errors.New("invalid role_history entry; role_arn must be a non-empty string")
		}
		if rawColor, hasColor := obj["color"]; hasColor {
			trimmed := bytes.TrimSpace(rawColor)
			if !bytes.Equal(trimmed, []byte("null")) {
				var color string
				if err := json.Unmarshal(trimmed, &color); err != nil || (color != "" && !validAccountColors[color]) {
					return nil, errors.New("invalid role_history entry; color must be a valid account color")
				}
			}
		}
		out = append(out, item)
	}
	if len(out) > maxRoleHistoryEntries {
		out = out[:maxRoleHistoryEntries]
	}
	return out, nil
}

func (h *Handler) registerPreferenceRoutes() {
	h.mux.HandleFunc("GET /api/console/preferences", func(w http.ResponseWriter, r *http.Request) {
		prefs, err := h.loadConsolePreferences(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, prefs)
	})

	h.mux.HandleFunc("PUT /api/console/preferences", func(w http.ResponseWriter, r *http.Request) {
		if h.deps.Store == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "preferences store unavailable"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxPreferencesBodyBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "preferences payload exceeds 65536 byte limit"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body: " + err.Error()})
			return
		}
		var patch map[string]json.RawMessage
		if err := json.Unmarshal(raw, &patch); err != nil || patch == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body must be a JSON object"})
			return
		}

		h.prefsMu.Lock()
		defer h.prefsMu.Unlock()

		tx, err := h.deps.Store.DB().BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		defer func() { _ = tx.Rollback() }()

		prefs, err := loadConsolePreferencesFrom(r.Context(), tx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		if v, ok := patch["theme_mode"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil || !validThemeModes[s] {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid theme_mode; must be light, dark, or system"})
				return
			}
			prefs.ThemeMode = s
		}
		if v, ok := patch["density_mode"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil || !validDensityModes[s] {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid density_mode; must be comfortable or compact"})
				return
			}
			prefs.DensityMode = s
		}
		if v, ok := patch["favorites"]; ok {
			var list []string
			if err := json.Unmarshal(v, &list); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid favorites; must be an array of strings"})
				return
			}
			if list == nil {
				list = []string{}
			}
			prefs.Favorites = list
		}
		if v, ok := patch["favorites_display"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil || !validFavoritesDisplays[s] {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid favorites_display; must be icon-and-text or icon-only"})
				return
			}
			prefs.FavoritesDisplay = s
		}
		if v, ok := patch["favorites_size"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil || !validFavoritesSizes[s] {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid favorites_size; must be small or large"})
				return
			}
			prefs.FavoritesSize = s
		}
		if v, ok := patch["recently_visited"]; ok {
			var list []string
			if err := json.Unmarshal(v, &list); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid recently_visited; must be an array of strings"})
				return
			}
			if list == nil {
				list = []string{}
			}
			prefs.RecentlyVisited = list
		}
		if v, ok := patch["account_colors"]; ok {
			var colors map[string]*string
			if err := json.Unmarshal(v, &colors); err != nil || colors == nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid account_colors; must be an object mapping account IDs to color names"})
				return
			}
			if prefs.AccountColors == nil {
				prefs.AccountColors = map[string]string{}
			}
			for acctID, colorPtr := range colors {
				if colorPtr == nil {
					delete(prefs.AccountColors, acctID)
					continue
				}
				if !validAccountColors[*colorPtr] {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid account color: " + *colorPtr})
					return
				}
				prefs.AccountColors[acctID] = *colorPtr
			}
		}
		if v, ok := patch["home_layout"]; ok {
			var layout []HomeWidgetLayout
			if err := json.Unmarshal(v, &layout); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid home_layout; must be an array of layout items"})
				return
			}
			if layout == nil {
				layout = []HomeWidgetLayout{}
			}
			prefs.HomeLayout = layout
		}
		if v, ok := patch["hidden_regions"]; ok {
			var list []string
			if err := json.Unmarshal(v, &list); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid hidden_regions; must be an array of strings"})
				return
			}
			if list == nil {
				list = []string{}
			}
			prefs.HiddenRegions = list
		}
		if v, ok := patch["default_region"]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid default_region; must be a string"})
				return
			}
			prefs.DefaultRegion = s
		}
		if v, ok := patch["role_history"]; ok {
			var list []json.RawMessage
			if err := json.Unmarshal(v, &list); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid role_history; must be an array"})
				return
			}
			validated, err := validateRoleHistory(list)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			prefs.RoleHistory = validated
		}

		prefs.normalize()
		if err := saveConsolePreferencesTo(r.Context(), tx, prefs); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, prefs)
	})
}
