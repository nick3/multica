package yunxiao

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRelatedContextScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		scope   Scope
		request string
	}{
		{"off by default", Scope{AllProjects: true}, `{"item":"item-1","space":"alpha","updated":100}`},
		{"product", Scope{TaskProject: "private", ReadRelated: true}, `{"item":"item-1","space":"alpha","updated":100}`},
		{"fixed projects", testScope, `{"item":"item-1","space":"alpha","updated":100}`},
		{"missing version", Scope{AllProjects: true, ReadRelated: true}, `{"item":"item-1","space":"alpha"}`},
		{"arbitrary target", Scope{AllProjects: true, ReadRelated: true}, `{"item":"item-1","space":"alpha","updated":100,"target":"item-2"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Client{Scope: tc.scope, connection: &fixtureReader{readFn: func(string, map[string]any) any { t.Fatal("accessed connector"); return nil }}}
			if _, err := c.Call(RelatedTool, []byte(tc.request)); err == nil {
				t.Fatal("unexpected access to related context")
			}
		})
	}
}

func TestRelatedContextRequiresCurrentPair(t *testing.T) {
	event := func(source, target, action string, at int64) relationEvent {
		v := relationEvent{ResourceID: source, ActionType: action, EventType: "workitem.association.changed", EventTime: at}
		v.Property.PropertyID = "ASSOCIATED"
		v.RelatedResource.ResourceID = target
		v.RelatedResource.ResourceType = "Workitem"
		return v
	}
	for _, scenario := range []string{"first", "second", "stale", "reassigned", "closed", "removed", "tie", "unverified", "invalid target", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			page := 1
			if scenario == "second" {
				page = 2
			}
			link := sampleItem(page + 1)
			link.Space.ID = "other-project"
			link.AssignedTo.ID = "another-account"
			link.Description = `{"htmlValue":"<p data-url='unneeded'>First &amp; second</p><script>ignored</script><p>Next</p>","jsonMLValue":["hidden"]}`
			source := sampleItem(1)
			switch scenario {
			case "stale":
				source.GmtModified++
			case "reassigned":
				source.AssignedTo.ID = "someone"
			case "closed":
				source.StatusStageID = "4"
			}
			requests := 0
			connection := &fixtureReader{readFn: func(method string, args map[string]any) any {
				if method == "get_current_user" {
					return map[string]string{"id": "self-id"}
				}
				if args["organizationId"] != "org" || len(args) != 2 {
					t.Fatalf("unscoped query %s", method)
				}
				requests++
				id := args["workItemId"]
				switch method {
				case "get_work_item":
					if id == source.ID {
						return source
					}
					if id != link.ID || requests != 4 {
						t.Fatal("target was not established by both sides")
					}
					if scenario == "invalid target" {
						return source
					}
					return link
				case "list_workitem_activities":
					if id == source.ID {
						first := event(source.ID, "item-2", "associate", 20)
						switch scenario {
						case "removed":
							return []relationEvent{event(source.ID, link.ID, "remove", 21), first}
						case "tie":
							return []relationEvent{first, event(source.ID, link.ID, "remove", 20)}
						case "unavailable":
							return nil
						}
						return []relationEvent{event(source.ID, "item-3", "associate", 10), first, first, event(source.ID, "item-2", "remove", 5)}
					}
					if id != link.ID {
						t.Fatal("unexpected target")
					}
					if scenario == "unverified" {
						return []relationEvent{event(link.ID, "unrelated", "associate", 40)}
					}
					return []relationEvent{event(link.ID, source.ID, "associate", 19)}
				default:
					t.Fatal("unexpected method", method)
					return nil
				}
			}}
			c := Client{Scope: Scope{Organization: "org", Account: "self-id", AllProjects: true, ReadRelated: true}, connection: connection}
			data, err := c.Call(RelatedTool, []byte(fmt.Sprintf(`{"space":"alpha","item":"item-1","updated":100,"page":%d}`, page)))
			switch scenario {
			case "first", "second":
				if err != nil {
					t.Fatal(err)
				}
				result := data.(relatedPage)
				if result.Reference == nil || result.Source != source.SerialNumber || result.Reference.Code != link.SerialNumber || result.HasMore != (page == 1) || result.Reference.Description != "First & second Next" {
					t.Fatalf("unexpected context %+v", result)
				}
				raw, _ := json.Marshal(data)
				for _, value := range []string{link.ID, link.AssignedTo.ID, "ignored", "unneeded", "hidden"} {
					if strings.Contains(string(raw), value) {
						t.Fatal("unexpected information in reference")
					}
				}
			case "removed", "tie":
				if err != nil || data.(relatedPage).Reference != nil || requests != 2 {
					t.Fatal("removed link followed")
				}
			default:
				expected := map[string]int{"stale": 1, "reassigned": 1, "closed": 1, "unverified": 3, "invalid target": 4, "unavailable": 2}
				if err == nil || requests != expected[scenario] || !connection.closed {
					t.Fatalf("did not stop at failed check: %d calls, %v", requests, err)
				}
			}
		})
	}
}
