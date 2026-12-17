package yunxiao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The service account is server-only. Never follow redirects with a PAT or
// allow a task, scope file or incoming request to select the upstream host.
const apiRoot = "https://openapi-rdc.aliyuncs.com/oapi/v1"

type directReader struct {
	ctx                 context.Context
	org, account, token string
	transport           http.RoundTripper
}

func (d *directReader) close() {}

func (d *directReader) request(path string, body any, dest any) (http.Header, error) {
	method := http.MethodGet
	var input []byte
	if body != nil {
		method = http.MethodPost
		var err error
		input, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(d.ctx, method, apiRoot+path, bytes.NewReader(input))
	if err != nil {
		return nil, errors.New("invalid Yunxiao request")
	}
	req.Header.Set("x-yunxiao-token", d.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 20 * time.Second, Transport: d.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Yunxiao unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Yunxiao HTTP %d", resp.StatusCode)
	}
	const limit = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, dest) != nil {
		return nil, errors.New("invalid Yunxiao response")
	}
	return resp.Header, nil
}

func (d *directReader) read(method string, args map[string]any, dest any) error {
	if method == "get_current_user" {
		_, err := d.request("/platform/user", nil, dest)
		return err
	}
	if !itemID.MatchString(d.org) || args["organizationId"] != d.org {
		return errors.New("invalid organization")
	}
	base := "/projex/organizations/" + d.org
	switch method {
	case "search_projects":
		_, err := d.request(base+"/projects:search", map[string]any{"page": args["page"], "perPage": args["perPage"]}, dest)
		return err
	case "search_workitems":
		filters := []map[string]any{{"fieldIdentifier": "assignedTo", "className": "user", "format": "list", "operator": "CONTAINS", "value": []string{d.account}, "toValue": nil}}
		if since, ok := args["updatedAfter"].(string); ok {
			filters = append(filters, map[string]any{"fieldIdentifier": "gmtModified", "className": "dateTime", "format": "input", "operator": "GREATER_THAN_OR_EQUAL", "value": []string{since + " 00:00:00"}, "toValue": nil})
		}
		conditions, _ := json.Marshal(map[string]any{"conditionGroups": []any{filters}})
		body := map[string]any{"category": args["category"], "spaceId": args["spaceId"], "conditions": string(conditions), "page": args["page"], "perPage": args["perPage"]}
		batch, ok := dest.(*searchBatch)
		if !ok || args["assignedTo"] != "self" || d.account == "" {
			return errors.New("invalid assignment search")
		}
		h, err := d.request(base+"/workitems:search", body, &batch.Items)
		if err != nil {
			return err
		}
		for key, p := range map[string]*int{"X-Page": &batch.Pagination.Page, "X-Total": &batch.Pagination.Total, "X-Total-Pages": &batch.Pagination.TotalPages} {
			*p, err = strconv.Atoi(h.Get(key))
			if err != nil || *p < 0 {
				return errors.New("invalid Yunxiao pagination")
			}
		}
		return nil
	case "get_work_item", "list_work_item_comments", "list_workitem_activities":
		id, _ := args["workItemId"].(string)
		if !itemID.MatchString(id) {
			return errors.New("invalid work item")
		}
		path := base + "/workitems/" + id
		switch method {
		case "list_work_item_comments":
			path += fmt.Sprintf("/comments?page=%d&perPage=%d", args["page"], args["perPage"])
		case "list_workitem_activities":
			path += "/activities"
		}
		_, err := d.request(path, nil, dest)
		return err
	default:
		return errors.New("unsupported Yunxiao operation")
	}
}

// NewDirect uses the same pagination, ownership and association checks as
// the local connector. A worker created for retries must retain this reader.
func NewDirect(ctx context.Context, org, account, token string) *Client {
	return &Client{Context: ctx, Scope: Scope{Organization: org, Account: account, AllProjects: true, ReadRelated: true}, direct: &directReader{ctx: ctx, org: org, account: account, token: token}}
}

type Identity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Verify the token's owner and a real project search before replacing a
// working connection. No workspace changes are made by this probe.
func (c *Client) Probe() (Identity, error) {
	var user Identity
	if c.direct == nil || c.direct.read("get_current_user", nil, &user) != nil || !itemID.MatchString(user.ID) {
		return Identity{}, errors.New("check the account and token")
	}
	c.Scope.Account, c.direct.account = user.ID, user.ID
	c.connection = c.direct
	projects, err := c.projects(1)
	if err != nil || len(projects.Projects) == 0 {
		return Identity{}, errors.New("check project access")
	}
	if _, err := c.list(arguments{Space: projects.Projects[0].ID, Page: 1}); err != nil {
		return Identity{}, errors.New("check work item read access")
	}
	return user, nil
}

// Both integer milliseconds and string timestamps occur in Projex responses.
func (a *assignment) UnmarshalJSON(data []byte) error {
	type plain assignment
	value := struct {
		*plain
		GmtModified json.RawMessage
	}{plain: (*plain)(a)}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	a.LogicalStatus = strings.ToUpper(a.LogicalStatus)
	var raw string
	if json.Unmarshal(value.GmtModified, &raw) != nil {
		raw = string(value.GmtModified)
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		a.GmtModified = n
		return nil
	}
	if stamp, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		a.GmtModified = stamp.UnixMilli()
		return nil
	}
	return errors.New("invalid assignment version")
}
