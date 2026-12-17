package yunxiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

const (
	ProjectsTool = "yunxiao_list_projects"
	ListTool     = "yunxiao_list_assignments"
	DetailTool   = "yunxiao_read_assignment"
	RelatedTool  = "yunxiao_read_related"
)

var itemID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var categories = []string{"Task", "Req", "Request", "Bug", "Risk", "Milestone", "Epic", "Feature", "Story", "SubTask", "Defect", "Workitem", "TestCase"}

type reader interface {
	read(string, map[string]any, any) error
	close()
}

type Client struct {
	Context    context.Context
	Scope      Scope
	connection reader
	direct     *directReader
}

func (c *Client) Close() {
	if c.connection != nil {
		c.connection.close()
		c.connection = nil
	}
}

func (c *Client) verifyAccount() error {
	if c.direct != nil {
		c.connection = c.direct
	}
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
	Status                                                                           struct{ ID, Name string }
	WorkitemType                                                                     struct{ Name string }
	Space, AssignedTo                                                                struct{ ID string }
}

func (s Scope) allowsSpace(id string) bool {
	return itemID.MatchString(id) && (s.AllProjects || s.TaskProject != "" || s.Spaces[id] != "")
}

// Milestones may have a null category in both list and detail responses.
func (a assignment) category() string {
	if a.CategoryID == "" && a.WorkitemType.Name == "里程碑" {
		return "Milestone"
	}
	return a.CategoryID
}

func (a assignment) check(scope Scope, space string) error {
	if a.Space.ID != space || !scope.allowsSpace(space) || a.AssignedTo.ID != scope.Account || !slices.Contains(categories, a.category()) || !itemID.MatchString(a.ID) ||
		!itemID.MatchString(a.SerialNumber) || a.GmtModified <= 0 || a.LogicalStatus == "" || a.Status.Name == "" || a.StatusStageID == "" {
		return errors.New("the assignment, project, or response changed; refresh the list before proceeding")
	}
	return nil
}

// Brief is the stable part of the MCP response used by scheduled intake.
type Brief struct {
	// Context is used for inbox suggestions only. Never send descriptions to the model in a scan report.
	Context        string `json:"-"`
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
	desc, _ := clip(a.Description, 4000)
	return Brief{Item: a.ID, Context: desc, Code: a.SerialNumber, Category: a.category(), Title: title, TitleTruncated: truncated, Status: a.Status.Name, Closed: closed, Updated: a.GmtModified, URL: "https://devops.aliyun.com/projex/task/" + a.SerialNumber}
}

func clip(value string, limit int) (string, bool) {
	units := []rune(value)
	if len(units) > limit {
		return string(units[:limit]), true
	}
	return value, false
}

type arguments struct {
	Space   string `json:"space"`
	Item    string `json:"item"`
	Page    int    `json:"page"`
	Since   string `json:"updated_after"`
	Offset  int    `json:"offset"`
	Updated int64  `json:"updated,omitempty"`
}

func (c *Client) Call(name string, raw json.RawMessage) (any, error) {
	var in arguments
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&in) != nil || in.Page < 0 || in.Offset < 0 || (name != ProjectsTool && !c.Scope.allowsSpace(in.Space)) {
		return nil, errors.New("provide an allowed project ID and valid arguments")
	}
	if in.Page == 0 {
		in.Page = 1
	}
	if in.Updated != 0 && name != RelatedTool {
		return nil, errors.New("updated is only valid for related context")
	}
	if c.Scope.TaskProject != "" {
		if name != DetailTool || !itemID.MatchString(in.Item) || !c.allowedAssignment(in) {
			return nil, errors.New("read only the source of the active product assignment")
		}
	}
	switch name {
	case ProjectsTool:
		if !c.Scope.AllProjects || in.Space != "" || in.Item != "" || in.Since != "" || in.Offset != 0 {
			return nil, errors.New("project discovery requires the director connection and a page number")
		}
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
	case RelatedTool:
		if !c.Scope.AllProjects || !c.Scope.ReadRelated || !itemID.MatchString(in.Item) || in.Updated <= 0 || in.Offset != 0 || in.Since != "" {
			return nil, errors.New("use the director connection and the current assignment ID and version")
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
	switch name {
	case ProjectsTool:
		result, err = c.projects(in.Page)
	case ListTool:
		result, err = c.list(in)
	case DetailTool:
		result, err = c.detail(in)
	case RelatedTool:
		result, err = c.related(in)
	}
	if err != nil {
		c.Close()
	}
	return result, err
}

// A product can own assignments from any project. Bind each read to the
// lead's current Multica task, including a review of its design child.
func (c *Client) allowedAssignment(in arguments) bool {
	token := os.Getenv("MULTICA_TOKEN")
	if !strings.HasPrefix(token, "mat_") || c.Scope.Server != os.Getenv("MULTICA_SERVER_URL") || c.Scope.Workspace != os.Getenv("MULTICA_WORKSPACE_ID") {
		return false
	}
	var source struct {
		Project                   string `json:"project_id"`
		Organization, Space, Item string
	}
	api := cli.NewAPIClient(c.Scope.Server, c.Scope.Workspace, token)
	err := api.GetJSON(c.Context, "/api/workbench/assignment", &source)
	return err == nil && source.Project == c.Scope.TaskProject && source.Organization == c.Scope.Organization && source.Space == in.Space && source.Item == in.Item
}

type searchBatch struct {
	Items      []assignment
	Pagination struct{ Page, Total, TotalPages int }
}

func (c *Client) list(in arguments) (Page, error) {
	const pageSize = 50
	params := map[string]any{"organizationId": c.Scope.Organization, "spaceId": in.Space, "assignedTo": "self", "category": strings.Join(categories, ","), "page": in.Page, "perPage": pageSize}
	if in.Since != "" {
		params["updatedAfter"] = in.Since
	}
	var batch searchBatch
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
	name := c.Scope.Spaces[in.Space]
	return Page{Organization: c.Scope.Organization, Space: in.Space, Name: name, Items: items, Page: p.Page, Total: p.Total, HasMore: p.Page < p.TotalPages}, nil
}

func (c *Client) readAssignment(in arguments) (assignment, error) {
	params := map[string]any{"organizationId": c.Scope.Organization, "workItemId": in.Item}
	var item assignment
	if err := c.connection.read("get_work_item", params, &item); err != nil {
		return assignment{}, err
	}
	if item.ID != in.Item {
		return assignment{}, errors.New("use the stable ID returned by the assignment list")
	}
	return item, item.check(c.Scope, in.Space)
}

func (c *Client) detail(in arguments) (any, error) {
	item, err := c.readAssignment(in)
	if err != nil {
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
	params := map[string]any{"organizationId": c.Scope.Organization, "workItemId": in.Item, "page": in.Page, "perPage": pageSize}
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
