package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const kindXRaySegment = "xray_segment"

type XRaySegment struct {
	ID       string `json:"Id"`
	TraceID  string `json:"TraceId"`
	Document string `json:"Document"`
}

type XRayService struct {
	store *Store
}

func NewXRayService(d *db.Store) *XRayService {
	return &XRayService{store: NewStore(d, "dataplane_resources")}
}

// RecordSegment stores a raw X-Ray segment document from internal AWS Arena instrumentation.
func (s *XRayService) RecordSegment(ctx context.Context, sid, acct, reg, rawDoc string) {
	if s == nil || s.store == nil || rawDoc == "" {
		return
	}
	var meta struct {
		ID      string `json:"id"`
		TraceID string `json:"trace_id"`
	}
	if json.Unmarshal([]byte(rawDoc), &meta) != nil || meta.TraceID == "" {
		return
	}
	if meta.ID == "" {
		meta.ID = randHex(8)
	}
	if reg == "" {
		reg = "us-east-1"
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindXRaySegment, meta.TraceID+"|"+meta.ID, XRaySegment{
		ID:       meta.ID,
		TraceID:  meta.TraceID,
		Document: rawDoc,
	})
}

func (s *XRayService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "PutTraceSegments":
		var req struct {
			TraceSegmentDocuments []string `json:"TraceSegmentDocuments"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		unprocessed := make([]map[string]string, 0)
		for _, doc := range req.TraceSegmentDocuments {
			var meta struct {
				ID      string `json:"id"`
				TraceID string `json:"trace_id"`
			}
			if err := json.Unmarshal([]byte(doc), &meta); err != nil || meta.TraceID == "" {
				unprocessed = append(unprocessed, map[string]string{"Id": meta.ID, "ErrorCode": "InvalidSegment", "Message": "invalid segment JSON"})
				continue
			}
			s.RecordSegment(ctx, sid, acct, reg, doc)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"UnprocessedTraceSegments": unprocessed})
		return true

	case "GetTraceSummaries":
		segs, _ := ListTyped[XRaySegment](ctx, s.store, sid, acct, reg, kindXRaySegment)
		type agg struct {
			id       string
			start    float64
			end      float64
			hasFault bool
			hasErr   bool
			name     string
		}
		byTrace := map[string]*agg{}
		for _, seg := range segs {
			var d struct {
				Name      string  `json:"name"`
				StartTime float64 `json:"start_time"`
				EndTime   float64 `json:"end_time"`
				Fault     bool    `json:"fault"`
				Error     bool    `json:"error"`
			}
			_ = json.Unmarshal([]byte(seg.Document), &d)
			a, ok := byTrace[seg.TraceID]
			if !ok {
				a = &agg{id: seg.TraceID, start: d.StartTime, end: d.EndTime, name: d.Name}
				byTrace[seg.TraceID] = a
			}
			if d.StartTime > 0 && (a.start == 0 || d.StartTime < a.start) {
				a.start = d.StartTime
			}
			if d.EndTime > a.end {
				a.end = d.EndTime
			}
			if d.Fault {
				a.hasFault = true
			}
			if d.Error {
				a.hasErr = true
			}
		}
		summaries := make([]map[string]any, 0, len(byTrace))
		for _, a := range byTrace {
			dur := a.end - a.start
			if dur < 0 {
				dur = 0
			}
			summaries = append(summaries, map[string]any{
				"Id":           a.id,
				"Duration":     dur,
				"ResponseTime": dur,
				"HasFault":     a.hasFault,
				"HasError":     a.hasErr,
				"Http":         map[string]any{"HttpStatus": map[bool]int{true: 500, false: 200}[a.hasFault]},
				"EntryPoint":   map[string]string{"Name": a.name},
			})
		}
		sort.Slice(summaries, func(i, j int) bool { return summaries[i]["Id"].(string) > summaries[j]["Id"].(string) })
		writeRESTJSON(w, http.StatusOK, map[string]any{"TraceSummaries": summaries, "TracesProcessedCount": len(summaries)})
		return true

	case "BatchGetTraces":
		var req struct {
			TraceIds []string `json:"TraceIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		want := map[string]bool{}
		for _, id := range req.TraceIds {
			want[id] = true
		}
		segs, _ := ListTyped[XRaySegment](ctx, s.store, sid, acct, reg, kindXRaySegment)
		byTrace := map[string][]map[string]string{}
		for _, seg := range segs {
			if len(want) > 0 && !want[seg.TraceID] {
				continue
			}
			byTrace[seg.TraceID] = append(byTrace[seg.TraceID], map[string]string{"Id": seg.ID, "Document": seg.Document})
		}
		traces := make([]map[string]any, 0, len(byTrace))
		for tid, list := range byTrace {
			traces = append(traces, map[string]any{"Id": tid, "Segments": list})
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"Traces": traces, "UnprocessedTraceIds": []string{}})
		return true

	case "GetServiceGraph":
		segs, _ := ListTyped[XRaySegment](ctx, s.store, sid, acct, reg, kindXRaySegment)
		type node struct {
			name     string
			origin   string
			refID    int
			total    int
			faults   int
			errors   int
			sumDur   float64
			edges    map[string]int
		}
		nodes := map[string]*node{}
		idToName := map[string]string{}
		type edgeRec struct {
			parentID string
			child    string
		}
		var rawEdges []edgeRec
		for _, seg := range segs {
			var d struct {
				ID        string  `json:"id"`
				ParentID  string  `json:"parent_id"`
				Name      string  `json:"name"`
				Origin    string  `json:"origin"`
				StartTime float64 `json:"start_time"`
				EndTime   float64 `json:"end_time"`
				Fault     bool    `json:"fault"`
				Error     bool    `json:"error"`
			}
			if json.Unmarshal([]byte(seg.Document), &d) != nil || d.Name == "" {
				continue
			}
			idToName[d.ID] = d.Name
			n, ok := nodes[d.Name]
			if !ok {
				n = &node{name: d.Name, origin: d.Origin, refID: len(nodes) + 1, edges: map[string]int{}}
				nodes[d.Name] = n
			}
			n.total++
			if d.Fault {
				n.faults++
			}
			if d.Error {
				n.errors++
			}
			if d.EndTime > d.StartTime {
				n.sumDur += d.EndTime - d.StartTime
			}
			if d.ParentID != "" {
				rawEdges = append(rawEdges, edgeRec{parentID: d.ParentID, child: d.Name})
			}
		}
		for _, er := range rawEdges {
			if pName, ok := idToName[er.parentID]; ok && pName != er.child {
				nodes[pName].edges[er.child]++
			}
		}
		now := float64(time.Now().UTC().Unix())
		services := make([]map[string]any, 0, len(nodes))
		for _, n := range nodes {
			edges := make([]map[string]any, 0, len(n.edges))
			for target, cnt := range n.edges {
				edges = append(edges, map[string]any{
					"ReferenceId": nodes[target].refID,
					"StartTime":   now,
					"EndTime":     now,
					"SummaryStatistics": map[string]any{
						"TotalCount": cnt,
					},
				})
			}
			services = append(services, map[string]any{
				"ReferenceId": n.refID,
				"Name":        n.name,
				"Names":       []string{n.name},
				"Type":        n.origin,
				"State":       "active",
				"Edges":       edges,
				"SummaryStatistics": map[string]any{
					"TotalCount":        n.total,
					"TotalResponseTime": n.sumDur,
					"ErrorStatistics":   map[string]any{"TotalCount": n.errors},
					"FaultStatistics":   map[string]any{"TotalCount": n.faults},
				},
			})
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"StartTime": now - 3600, "EndTime": now, "Services": services})
		return true

	case "PutTelemetryRecords":
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetSamplingRules":
		writeRESTJSON(w, http.StatusOK, map[string]any{"SamplingRuleRecords": []any{}})
		return true
	}
	return false
}
