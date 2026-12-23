package ec2cp

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const prefixListKind = "prefix_list"

type PrefixListEntry struct {
	Cidr        string `json:"cidr"`
	Description string `json:"description,omitempty"`
}

type ManagedPrefixList struct {
	ID             string            `json:"id"`
	Arn            string            `json:"arn"`
	Name           string            `json:"name"`
	AddressFamily  string            `json:"address_family"` // IPv4 | IPv6
	MaxEntries     int               `json:"max_entries"`
	Version        int               `json:"version"`
	State          string            `json:"state"`
	OwnerID        string            `json:"owner_id"`
	Region         string            `json:"region"`
	Entries        []PrefixListEntry `json:"entries,omitempty"`
}

func (s *Service) handlePrefixLists(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateManagedPrefixList":
		name := strings.TrimSpace(r.FormValue("PrefixListName"))
		if name == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "PrefixListName is required")
			return true
		}
		fam := strings.TrimSpace(r.FormValue("AddressFamily"))
		if fam == "" {
			fam = "IPv4"
		}
		maxEntries, _ := strconv.Atoi(r.FormValue("MaxEntries"))
		if maxEntries <= 0 {
			maxEntries = 10
		}
		var entries []PrefixListEntry
		for i := 1; ; i++ {
			cidr := strings.TrimSpace(r.FormValue(fmt.Sprintf("Entry.%d.Cidr", i)))
			if cidr == "" {
				break
			}
			entries = append(entries, PrefixListEntry{
				Cidr:        cidr,
				Description: r.FormValue(fmt.Sprintf("Entry.%d.Description", i)),
			})
		}
		plID := newID("pl-")
		pl := ManagedPrefixList{
			ID:            plID,
			Arn:           ec2ARN(reg, acct, "prefix-list", plID),
			Name:          name,
			AddressFamily: fam,
			MaxEntries:    maxEntries,
			Version:       1,
			State:         "create-complete",
			OwnerID:       acct,
			Region:        reg,
			Entries:       entries,
		}
		_ = s.store.Put(ctx, sid, acct, reg, prefixListKind, pl.ID, pl)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateManagedPrefixListResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-pl</requestId><prefixList>%s</prefixList></CreateManagedPrefixListResponse>`, renderPrefixListXML(pl)))
		return true

	case "DescribeManagedPrefixLists":
		list, _ := ListTypedByAccount[ManagedPrefixList](ctx, s.store, sid, acct, prefixListKind)
		seen := map[string]bool{}
		out := make([]ManagedPrefixList, 0, len(list))
		for _, pl := range list {
			if pl.Region == "" || pl.Region == reg {
				out = append(out, pl)
				seen[pl.ID] = true
			}
		}
		if res := s.ramResolver(); res != nil {
			for _, sharedARN := range res.SharedResourceARNs(ctx, sid, acct, reg, "prefix-list") {
				idx := strings.LastIndex(sharedARN, "/")
				if idx < 0 || idx+1 >= len(sharedARN) {
					continue
				}
				id := sharedARN[idx+1:]
				if seen[id] {
					continue
				}
				var pl ManagedPrefixList
				if ok, _ := s.store.Get(ctx, sid, prefixListKind, id, &pl); ok {
					out = append(out, pl)
					seen[id] = true
				}
			}
		}
		filterIDs := map[string]bool{}
		for i := 1; ; i++ {
			id := strings.TrimSpace(r.FormValue(fmt.Sprintf("PrefixListId.%d", i)))
			if id == "" {
				break
			}
			filterIDs[id] = true
		}
		var b strings.Builder
		b.WriteString(`<DescribeManagedPrefixListsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-pl</requestId><prefixListSet>`)
		for _, pl := range out {
			if len(filterIDs) > 0 && !filterIDs[pl.ID] {
				continue
			}
			b.WriteString(`<item>` + renderPrefixListXML(pl) + `</item>`)
		}
		b.WriteString(`</prefixListSet></DescribeManagedPrefixListsResponse>`)
		writeEC2XML(w, http.StatusOK, b.String())
		return true

	case "ModifyManagedPrefixList":
		plID := strings.TrimSpace(r.FormValue("PrefixListId"))
		var pl ManagedPrefixList
		if ok, _ := s.store.Get(ctx, sid, prefixListKind, plID, &pl); !ok || pl.OwnerID != acct {
			writeEC2Error(w, http.StatusNotFound, "InvalidPrefixListID.NotFound", "The prefix list "+plID+" does not exist.")
			return true
		}
		if nm := strings.TrimSpace(r.FormValue("PrefixListName")); nm != "" {
			pl.Name = nm
		}
		rm := map[string]bool{}
		for i := 1; ; i++ {
			c := strings.TrimSpace(r.FormValue(fmt.Sprintf("RemoveEntry.%d.Cidr", i)))
			if c == "" {
				break
			}
			rm[c] = true
		}
		if len(rm) > 0 {
			var kept []PrefixListEntry
			for _, e := range pl.Entries {
				if !rm[e.Cidr] {
					kept = append(kept, e)
				}
			}
			pl.Entries = kept
		}
		for i := 1; ; i++ {
			c := strings.TrimSpace(r.FormValue(fmt.Sprintf("AddEntry.%d.Cidr", i)))
			if c == "" {
				break
			}
			pl.Entries = append(pl.Entries, PrefixListEntry{
				Cidr:        c,
				Description: r.FormValue(fmt.Sprintf("AddEntry.%d.Description", i)),
			})
		}
		pl.Version++
		pl.State = "modify-complete"
		_ = s.store.Put(ctx, sid, acct, reg, prefixListKind, pl.ID, pl)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<ModifyManagedPrefixListResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-pl</requestId><prefixList>%s</prefixList></ModifyManagedPrefixListResponse>`, renderPrefixListXML(pl)))
		return true

	case "GetManagedPrefixListEntries":
		plID := strings.TrimSpace(r.FormValue("PrefixListId"))
		var pl ManagedPrefixList
		if ok, _ := s.store.Get(ctx, sid, prefixListKind, plID, &pl); !ok {
			writeEC2Error(w, http.StatusNotFound, "InvalidPrefixListID.NotFound", "The prefix list "+plID+" does not exist.")
			return true
		}
		if pl.OwnerID != acct {
			res := s.ramResolver()
			if res == nil || !res.IsSharedWith(ctx, sid, pl.Arn, acct) {
				writeEC2Error(w, http.StatusNotFound, "InvalidPrefixListID.NotFound", "The prefix list "+plID+" does not exist.")
				return true
			}
		}
		var b strings.Builder
		b.WriteString(`<GetManagedPrefixListEntriesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-pl</requestId><entrySet>`)
		for _, e := range pl.Entries {
			fmt.Fprintf(&b, `<item><cidr>%s</cidr><description>%s</description></item>`, xmlEsc(e.Cidr), xmlEsc(e.Description))
		}
		b.WriteString(`</entrySet></GetManagedPrefixListEntriesResponse>`)
		writeEC2XML(w, http.StatusOK, b.String())
		return true

	case "DeleteManagedPrefixList":
		plID := strings.TrimSpace(r.FormValue("PrefixListId"))
		var pl ManagedPrefixList
		if ok, _ := s.store.Get(ctx, sid, prefixListKind, plID, &pl); !ok || pl.OwnerID != acct {
			writeEC2Error(w, http.StatusNotFound, "InvalidPrefixListID.NotFound", "The prefix list "+plID+" does not exist.")
			return true
		}
		pl.State = "delete-complete"
		_ = s.store.Delete(ctx, sid, prefixListKind, plID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteManagedPrefixListResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-pl</requestId><prefixList>%s</prefixList></DeleteManagedPrefixListResponse>`, renderPrefixListXML(pl)))
		return true
	}
	return false
}

func renderPrefixListXML(pl ManagedPrefixList) string {
	return fmt.Sprintf(`<prefixListId>%s</prefixListId><prefixListArn>%s</prefixListArn><prefixListName>%s</prefixListName><addressFamily>%s</addressFamily><maxEntries>%d</maxEntries><version>%d</version><state>%s</state><ownerId>%s</ownerId>`,
		xmlEsc(pl.ID), xmlEsc(pl.Arn), xmlEsc(pl.Name), xmlEsc(pl.AddressFamily), pl.MaxEntries, pl.Version, xmlEsc(pl.State), xmlEsc(pl.OwnerID))
}
