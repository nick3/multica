package yunxiao

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/codexapps"
)

type fixtureReader struct {
	readFn func(string, map[string]any) any
	closed bool
}

func (r *fixtureReader) close() { r.closed = true }
func (r *fixtureReader) read(method string, args map[string]any, target any) error {
	value := r.readFn(method, args)
	if value == nil {
		return errors.New("unexpected method")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func sampleItem(n int) assignment {
	item := assignment{ID: fmt.Sprintf("item-%d", n), SerialNumber: fmt.Sprintf("EX-%d", n), CategoryID: "Req", Subject: "Product request", GmtModified: 100, LogicalStatus: "NORMAL", StatusStageID: "1"}
	item.Space.ID, item.AssignedTo.ID, item.Status.Name = "alpha", "self-id", "Open"
	return item
}

var testScope = Scope{Account: "self-id", Organization: "example", Spaces: map[string]string{"alpha": "Product"}}

func TestAssignmentScanRejectsAmbiguousRead(t *testing.T) {
	for _, problem := range []string{"", "account", "owner", "project", "duplicate", "partial", "different count", "zero pages"} {
		t.Run(problem, func(t *testing.T) {
			r := &fixtureReader{readFn: func(method string, args map[string]any) any {
				if method == "get_current_user" {
					if problem == "account" {
						return map[string]string{"id": "another"}
					}
					return map[string]string{"id": testScope.Account}
				}
				if method != "search_workitems" || args["organizationId"] != testScope.Organization || args["spaceId"] != "alpha" || args["assignedTo"] != "self" || args["perPage"] != 50 {
					t.Fatal("unexpected assignment query")
				}
				page := args["page"].(int)
				total, pages := 51, 2
				if problem == "different count" && page == 2 {
					total++
				}
				if problem == "zero pages" {
					pages = 0
				}
				var items []assignment
				for n := 50 * (page - 1); n < min(50*page, total); n++ {
					items = append(items, sampleItem(n))
				}
				if page == 2 {
					switch problem {
					case "owner":
						items[0].AssignedTo.ID = "another"
					case "project":
						items[0].Space.ID = "other"
					case "partial":
						items = nil
					case "duplicate":
						items[0] = sampleItem(0)
					default:
						items[0].StatusStageID = "4"
					}
				}
				return map[string]any{"items": items, "pagination": map[string]int{"page": page, "total": total, "totalPages": pages}}
			}}
			c := Client{Scope: testScope, connection: r}
			defer c.Close()
			batch, err := c.Scan(t.Context())
			if problem != "" {
				if err == nil || batch != nil {
					t.Fatalf("partial result for %s", problem)
				}
				return
			}
			if err != nil || len(batch.Items["alpha"]) != 51 || !batch.Items["alpha"][50].Closed || batch.Items["alpha"][0].Closed {
				t.Fatalf("bad scan %v", err)
			}
		})
	}
}

func TestAssignmentDetailPagingAndScope(t *testing.T) {
	reads := 0
	r := &fixtureReader{readFn: func(method string, args map[string]any) any {
		reads++
		if method == "get_current_user" {
			return map[string]string{"id": testScope.Account}
		}
		if args["workItemId"] != "item-1" || args["organizationId"] != testScope.Organization {
			t.Fatal("wrong scope")
		}
		switch method {
		case "get_work_item":
			item := sampleItem(1)
			item.Description = strings.Repeat("✎", 12000) + "end"
			return item
		case "list_work_item_comments":
			if args["perPage"] != 20 || args["page"] != 2 {
				t.Fatal("wrong comment window")
			}
			return []map[string]any{{"id": 1, "content": strings.Repeat("Z", 1201)}}
		}
		return nil
	}}
	c := Client{Scope: testScope, connection: r}
	for _, in := range []struct{ name, raw string }{
		{ListTool, `{"space":"outside"}`}, {ListTool, `{"space":"alpha","assignedTo":"any"}`},
		{DetailTool, `{"space":"alpha","item":"../1"}`}, {"write", `{"space":"alpha"}`},
	} {
		if _, err := c.Call(in.name, []byte(in.raw)); err == nil || reads != 0 {
			t.Fatalf("unexpectedly allowed %s", in.name)
		}
	}
	for _, offset := range []int{0, 12000} {
		args, _ := json.Marshal(arguments{Space: "alpha", Item: "item-1", Page: 2, Offset: offset})
		result, err := c.Call(DetailTool, args)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(result)
		var row struct {
			Description string
			Next        int `json:"next_offset"`
			Comments    []struct{ Truncated bool }
		}
		if json.Unmarshal(raw, &row) != nil || len(row.Comments) != 1 || !row.Comments[0].Truncated {
			t.Fatal("missing truncation")
		}
		if offset == 0 && row.Next != 12000 || offset != 0 && (row.Next != 0 || row.Description != "end") {
			t.Fatal("incorrect Unicode offset")
		}
	}
	if _, err := c.Call(DetailTool, []byte(`{"space":"alpha","item":"item-1","offset":99999}`)); err == nil || !r.closed {
		t.Fatal("bad cursor should force a fresh connection")
	}
}

func TestConnectorRequiresReadOnlyTools(t *testing.T) {
	tools := map[string]codexapps.Tool{"app.yunxiao_connection_status": {}}
	conn := connector{session: &codexapps.Session{Tools: tools}}
	var tool codexapps.Tool
	tool.Annotations.ReadOnlyHint = true
	for _, method := range []string{"get_current_user", "get_work_item", "search_workitems", "list_work_item_comments"} {
		tools["app."+method] = tool
	}
	if err := conn.checkTools(); err != nil {
		t.Fatal(err)
	}
	if err := conn.read("add_comment", nil, nil); err == nil {
		t.Fatal("write accepted")
	}
	tools["app.get_work_item"] = codexapps.Tool{}
	other := connector{session: conn.session}
	if other.checkTools() == nil {
		t.Fatal("missing read-only annotation accepted")
	}
}
