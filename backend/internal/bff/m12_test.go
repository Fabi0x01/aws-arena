package bff

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func TestM12RoutesNilSessionReturn410(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m12.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	sm := arena.NewSessionManager(d, fake, emulator.NewManager(fake, "img"), nil)
	h := New(Deps{
		Sessions:   sm,
		CloudTrail: cloudtrail.NewService(d),
	})

	routes := []struct {
		method, path string
		body         string
	}{
		{http.MethodGet, "/api/console/cloudwatch/overview", ""},
		{http.MethodGet, "/api/console/cloudwatch/dashboard?name=d1", ""},
		{http.MethodGet, "/api/console/cloudwatch/metric-stats?namespace=N&metricName=M", ""},
		{http.MethodGet, "/api/console/logs/metric-filters?logGroupName=/a", ""},
		{http.MethodPost, "/api/console/logs/filter", `{"logGroupName":"/a"}`},
		{http.MethodPost, "/api/console/logs/insights-query", `{"logGroupName":"/a","queryString":"fields @message"}`},
		{http.MethodGet, "/api/console/cloudtrail/events", ""},
		{http.MethodGet, "/api/console/cloudtrail/trail-detail?name=t1", ""},
		{http.MethodGet, "/api/console/config/overview", ""},
		{http.MethodGet, "/api/console/guardduty/overview", ""},
		{http.MethodGet, "/api/console/xray/overview", ""},
		{http.MethodGet, "/api/console/xray/trace?id=1-abc-def", ""},
	}
	for _, rt := range routes {
		req := httptest.NewRequest(rt.method, rt.path, bytes.NewReader([]byte(rt.body)))
		req.Host = "s-expired.console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("%s %s: expected 410 on nil session, got %d %s", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
}
