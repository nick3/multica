package yunxiao

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWritebackOperations(t *testing.T) {
	c := NewDirect(t.Context(), "org", "self-id", "private")
	item := sampleItem(1)
	item.Status.ID = "todo"
	const path = "/oapi/v1/projex/organizations/org/workitems/item-1"
	writes, comments, uploads := 0, 0, 0
	c.direct.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "openapi-rdc.aliyuncs.com" || r.Header.Get("x-yunxiao-token") != "private" {
			t.Fatal("wrong destination")
		}
		res := &http.Response{StatusCode: 200, Header: http.Header{}}
		var data any
		switch r.Method + " " + r.URL.Path {
		case "GET /oapi/v1/platform/user":
			data = Identity{ID: "self-id"}
		case "GET " + path:
			data = item
		case "GET " + path + "/workflow":
			data = map[string]any{"defaultStatusId": "todo", "statuses": []workflowStatus{{ID: "doing", NameEn: "In Progress"}, {ID: "test", Name: "Testing"}}}
		case "PUT " + path:
			writes++
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Fatal("bad update")
			}
			if body["status"] != "" {
				if len(body) != 1 {
					t.Fatal("extra fields")
				}
				item.Status.ID = body["status"]
			} else if body["description"] != "new content" || body["formatType"] != "MARKDOWN" {
				t.Fatal("description")
			}
			item.GmtModified++
			res.StatusCode = 204
		case "POST " + path + "/attachments":
			uploads++
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			data = map[string]string{"id": "upload", "embedUrl": "https://img.example/embed/1", "url": "https://example.test/private-link"}
		case "POST " + path + "/comments":
			comments++
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["formatType"] != "MARKDOWN" || !strings.Contains(body["content"], "https://img.example/embed/1") || !strings.Contains(body["content"], "https://www.figma.com/") || strings.Contains(body["content"], "private-link") {
				t.Fatal("wrong public result")
			}
			data = map[string]string{"id": "comment"}
		default:
			t.Fatal("unexpected request", r.URL.Path)
		}
		b, _ := json.Marshal(data)
		res.Body = io.NopCloser(strings.NewReader(string(b)))
		return res, nil
	})
	in := WriteRequest{Space: "alpha", Item: "item-1", Version: 99, Kind: "start"}
	if _, err := c.Write(in); err == nil || writes != 0 {
		t.Fatal("stale write")
	}
	in.Version = 100
	item.AssignedTo.ID = "other"
	if _, err := c.Write(in); err == nil || writes != 0 {
		t.Fatal("foreign write")
	}
	item.AssignedTo.ID = "self-id"
	item.Status.ID = "test"
	if _, err := c.Write(in); err == nil || writes != 0 {
		t.Fatal("regressed status")
	}
	item.Status.ID = "todo"
	if v, err := c.Write(in); err != nil || v != 101 || item.Status.ID != "doing" {
		t.Fatal(v, err)
	}
	in.Version = 101
	if _, err := c.Write(in); err != nil || writes != 1 {
		t.Fatal("duplicated start")
	}
	in.Kind = "description"
	in.Text = "new content"
	if v, err := c.Write(in); err != nil || v != 0 || writes != 2 {
		t.Fatal("description needs review", v, err)
	}
	in.Version = 102
	in.Kind = "delivery"
	in.Text = "Approved changes"
	in.Figma = "https://www.figma.com/design/example?node-id=4-5"
	in.Image = []byte("\x89PNG\r\n\x1a\n")
	if _, err := c.Write(in); err != nil || uploads != 1 || comments != 1 {
		t.Fatal("delivery", err)
	}
}
func TestNoAmbiguousStart(t *testing.T) {
	if _, err := targetStatus([]workflowStatus{{ID: "a", Name: "处理中"}, {ID: "b", Name: "进行中"}}, "", true); err == nil {
		t.Fatal("ambiguous target")
	}
}
