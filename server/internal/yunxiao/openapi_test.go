package yunxiao

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestYunxiaoServiceAccount(t *testing.T) {
	c := NewDirect(t.Context(), "org", "", "fake-token")
	defer c.Close()
	item := sampleItem(1)
	missingTotal := false
	c.direct.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("x-yunxiao-token") != "fake-token" || r.URL.Host != "openapi-rdc.aliyuncs.com" || r.URL.Scheme != "https" || strings.Contains(r.URL.String(), "fake-token") {
			t.Fatal("wrong auth or endpoint")
		}
		res := &http.Response{StatusCode: 200, Header: http.Header{}}
		var data any
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /oapi/v1/platform/user":
			data = Identity{ID: "self-id", Name: "Service"}
		case "POST /oapi/v1/projex/organizations/org/projects:search":
			data = []Project{{ID: "alpha", Name: "Product"}}
		case "POST /oapi/v1/projex/organizations/org/workitems:search":
			var params struct {
				SpaceID, Conditions string
				Page, PerPage       int
			}
			if json.NewDecoder(r.Body).Decode(&params) != nil || params.SpaceID != "alpha" || params.Page != 1 || params.PerPage != 50 || !strings.Contains(params.Conditions, `"fieldIdentifier":"assignedTo"`) || !strings.Contains(params.Conditions, `"value":["self-id"]`) {
				t.Fatal("bad assignment filter")
			}
			res.Header.Set("X-Page", "1")
			if !missingTotal {
				res.Header.Set("X-Total", "1")
			}
			res.Header.Set("X-Total-Pages", "1")
			data = []assignment{item}
		case "GET /oapi/v1/projex/organizations/org/workitems/item-1":
			data = item
		case "GET /oapi/v1/projex/organizations/org/workitems/item-1/comments?page=1&perPage=20":
			data = []any{}
		case "GET /oapi/v1/projex/organizations/org/workitems/item-1/activities":
			data = []any{}
		default:
			t.Fatal("unexpected operation", r.URL)
		}
		raw, _ := json.Marshal(data)
		res.Body = io.NopCloser(strings.NewReader(string(raw)))
		return res, nil
	})
	user, err := c.Probe()
	if err != nil || user.ID != "self-id" {
		t.Fatal("identity", err)
	}
	snap, err := c.Scan(t.Context())
	if err != nil || len(snap.Items["alpha"]) != 1 || snap.Items["alpha"][0].Closed {
		t.Fatal("scan", err)
	}
	for tool, body := range map[string]string{DetailTool: `{"space":"alpha","item":"item-1"}`, RelatedTool: `{"space":"alpha","item":"item-1","updated":100}`} {
		if _, err = c.Call(tool, []byte(body)); err != nil {
			t.Fatal(tool, err)
		}
	}
	item.AssignedTo.ID = "other"
	if _, err = c.Scan(t.Context()); err == nil {
		t.Fatal("accepted another account")
	}
	item.AssignedTo.ID = "self-id"
	missingTotal = true
	if _, err = c.Scan(t.Context()); err == nil {
		t.Fatal("incomplete page accepted")
	}
	for _, stamp := range []string{`"1700000000000"`, `1700000000000`, `"2023-11-14T22:13:20Z"`} {
		var a assignment
		if json.Unmarshal([]byte(fmt.Sprintf(`{"gmtModified":%s,"logicalStatus":"normal"}`, stamp)), &a) != nil || a.GmtModified != 1700000000000 || a.LogicalStatus != "NORMAL" {
			t.Fatal("unexpected source version", stamp)
		}
	}
}

func TestYunxiaoRejectsRedirect(t *testing.T) {
	c := NewDirect(t.Context(), "org", "account", "fake-token")
	calls := 0
	c.direct.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader("fake-token"))}, nil
	})
	if err := c.verifyAccount(); err == nil || calls != 1 || strings.Contains(err.Error(), "fake-token") {
		t.Fatal("unexpected redirect or secret disclosure")
	}
}
