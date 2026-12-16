package yunxiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	ListTool   = "yunxiao_list_assignments"
	DetailTool = "yunxiao_read_assignment"
)

var itemID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var categories = []string{"Task", "Req", "Request", "Bug"}

type reader interface {
	read(string, map[string]any, any) error
	close()
}

type Client struct {
	Context    context.Context
	Scope      Scope
	connection reader
}

func (c *Client) Close() {
	if c.connection != nil {
		c.connection.close()
		c.connection = nil
	}
}

func (c *Client) verifyAccount() error {
	if c.connection == nil {
		ctx := c.Context
		if ctx == nil {
			ctx = context.Background()
		}
		connection, err := openConnector(ctx, c.Scope)
		if err != nil {
			return err
		}
		c.connection = connection
	}
	var current struct{ ID string }
	if err := c.connection.read("get_current_user", map[string]any{}, &current); err != nil {
		return err
	}
	if current.ID == "" || current.ID != c.Scope.Account {
		return errors.New("the signed-in account changed; check the configured connection")
	}
	return nil
}

type assignment struct {
	ID, SerialNumber, Subject, CategoryID, LogicalStatus, StatusStageID, Description string
	GmtModified                                                                      int64
	Status                                                                           struct{ Name string }
	Space, AssignedTo                                                                struct{ ID string }
}

func (a assignment) check(scope Scope, space string) error {
	if a.Space.ID != space || scope.Spaces[space] == "" || a.AssignedTo.ID != scope.Account || !slices.Contains(categories, a.CategoryID) || !itemID.MatchString(a.ID) ||
		!itemID.MatchString(a.SerialNumber) || a.GmtModified <= 0 || a.LogicalStatus == "" || a.Status.Name == "" || a.StatusStageID == "" {
		return errors.New("the assignment, project, or response changed; refresh the list before proceeding")
	}
	return nil
}

// Brief is the stable part of the MCP response used by scheduled intake.
type Brief struct {
	Item           string `json:"item"`
	Code           string `json:"code"`
	Category       string `json:"category"`
	Title          string `json:"title"`
	TitleTruncated bool   `json:"title_truncated"`
	Status         string `json:"status"`
	Closed         bool   `json:"closed"`
	Updated        int64  `json:"updated"`
	URL            string `json:"url"`
}

type Page struct {
	Organization string  `json:"organization"`
	Space        string  `json:"space"`
	Name         string  `json:"name"`
	Items        []Brief `json:"items"`
	Page         int     `json:"page"`
	Total        int     `json:"total"`
	HasMore      bool    `json:"has_more"`
}

func (a assignment) brief() Brief {
	closed := a.LogicalStatus != "NORMAL" || a.StatusStageID == "4" || a.StatusStageID == "5" || slices.Contains([]string{"已关闭", "已完成", "已取消", "已归档", "已拒绝", "已废弃"}, a.Status.Name)
	title, truncated := clip(a.Subject, 350)
	return Brief{Item: a.ID, Code: a.SerialNumber, Category: a.CategoryID, Title: title, TitleTruncated: truncated, Status: a.Status.Name, Closed: closed, Updated: a.GmtModified, URL: "https://devops.aliyun.com/projex/task/" + a.SerialNumber}
}

func clip(value string, limit int) (string, bool) {
	units := []rune(value)
	if len(units) > limit {
		return string(units[:limit]), true
	}
	return value, false
}

type arguments struct {
	Space  string `json:"space"`
	Item   string `json:"item"`
	Page   int    `json:"page"`
	Since  string `json:"updated_after"`
	Offset int    `json:"offset"`
}

func (c *Client) Call(name string, raw json.RawMessage) (any, error) {
	var in arguments
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&in) != nil || c.Scope.Spaces[in.Space] == "" || in.Page < 0 || in.Offset < 0 {
		return nil, errors.New("provide an allowed project ID and valid arguments")
	}
	if in.Page == 0 {
		in.Page = 1
	}
	switch name {
	case ListTool:
		if in.Item != "" || in.Offset != 0 || in.Page > 200 {
			return nil, errors.New("use pages 1 to 200 or narrow updated_after")
		}
		if in.Since != "" {
			if _, err := time.Parse("2006-01-02", in.Since); err != nil {
				return nil, errors.New("updated_after must use YYYY-MM-DD")
			}
		}
	case DetailTool:
		if !itemID.MatchString(in.Item) || in.Page > 500 || in.Since != "" {
			return nil, errors.New("use an assignment's stable item ID and a valid comment page")
		}
	default:
		return nil, errors.New("unsupported read operation")
	}
	if err := c.verifyAccount(); err != nil {
		c.Close()
		return nil, err
	}
	var result any
	var err error
	if name == ListTool {
		result, err = c.list(in)
	} else {
		result, err = c.detail(in)
	}
	if err != nil {
		c.Close()
	}
	return result, err
}

func (c *Client) list(in arguments) (Page, error) {
	const pageSize = 50
	params := map[string]any{"organizationId": c.Scope.Organization, "spaceId": in.Space, "assignedTo": "self", "category": strings.Join(categories, ","), "page": in.Page, "perPage": pageSize}
	if in.Since != "" {
		params["updatedAfter"] = in.Since
	}
	var batch struct {
		Items      []assignment
		Pagination struct{ Page, Total, TotalPages int }
	}
	if err := c.connection.read("search_workitems", params, &batch); err != nil {
		return Page{}, err
	}
	p := batch.Pagination
	if p.Total > 10000 {
		return Page{}, errors.New("over 10000 matches; narrow updated_after")
	}
	if p.Page != in.Page || p.Total < 0 || p.TotalPages < 0 || len(batch.Items) != min(pageSize, max(0, p.Total-(p.Page-1)*pageSize)) || (p.Total > 0 && p.TotalPages != (p.Total+pageSize-1)/pageSize) {
		return Page{}, errors.New("inconsistent pagination; refresh the assignment list")
	}
	items := make([]Brief, 0, len(batch.Items))
	seen := make(map[string]bool)
	for _, item := range batch.Items {
		if err := item.check(c.Scope, in.Space); err != nil {
			return Page{}, err
		}
		if seen[item.ID] {
			return Page{}, errors.New("duplicate page entry; refresh the assignment list")
		}
		items = append(items, item.brief())
		seen[item.ID] = true
	}
	return Page{Organization: c.Scope.Organization, Space: in.Space, Name: c.Scope.Spaces[in.Space], Items: items, Page: p.Page, Total: p.Total, HasMore: p.Page < p.TotalPages}, nil
}

func (c *Client) detail(in arguments) (any, error) {
	params := map[string]any{"organizationId": c.Scope.Organization, "workItemId": in.Item}
	var item assignment
	if err := c.connection.read("get_work_item", params, &item); err != nil {
		return nil, err
	}
	if item.ID != in.Item {
		return nil, errors.New("use the stable ID returned by the assignment list")
	}
	if err := item.check(c.Scope, in.Space); err != nil {
		return nil, err
	}
	text := []rune(item.Description)
	if in.Offset > len(text) {
		return nil, fmt.Errorf("description has %d characters; refresh the first page", len(text))
	}
	end := min(in.Offset+12000, len(text))
	result := struct {
		Brief
		Description  string           `json:"description"`
		NextOffset   int              `json:"next_offset,omitempty"`
		Comments     []map[string]any `json:"comments"`
		CommentPage  int              `json:"comment_page"`
		MoreComments bool             `json:"may_have_more_comments"`
	}{Brief: item.brief(), Description: string(text[in.Offset:end]), CommentPage: in.Page}
	if end < len(text) {
		result.NextOffset = end
	}
	const pageSize = 20
	params["page"], params["perPage"] = in.Page, pageSize
	var notes []struct {
		ID       json.RawMessage `json:"id"`
		Content  string          `json:"content"`
		ParentID json.RawMessage `json:"parentId"`
	}
	if err := c.connection.read("list_work_item_comments", params, &notes); err != nil {
		return nil, err
	}
	comments := make([]map[string]any, 0, len(notes))
	for _, note := range notes {
		content, truncated := clip(note.Content, 1200)
		comments = append(comments, map[string]any{"id": note.ID, "content": content, "parent": note.ParentID, "truncated": truncated})
	}
	result.Comments, result.MoreComments = comments, len(notes) == pageSize
	return result, nil
}
