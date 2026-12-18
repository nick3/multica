// Package figmadraft exposes scoped Figma reads and declarative
// design operations. It never executes JavaScript supplied by an agent.
package figmadraft

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/codexapps"
)

//go:embed draft.js
var compose string

var nodePattern = regexp.MustCompile(`^I?[0-9]+:[0-9]+(?:;[0-9]+:[0-9]+)*$`)

type scope struct {
	TaskFiles bool     `json:"task_files"`
	Codex     string   `json:"codex"`
	Files     []string `json:"files"`
	Drafts    bool     `json:"drafts"`
	Server    string   `json:"server"`
	Workspace string   `json:"workspace"`
}

type freshCopy struct {
	Repair    *labelRepair
	Task      string
	Grant     grant
	Key, Name string
	Nodes     map[string]bool
}

// An operator can recover a lost create response with a private receipt
// after comparing the page inventory, marker and cloned subtree. The model
// cannot submit a receipt or select its location.
type copyReceipt struct {
	Repair    *labelRepair
	ID        string
	Grant     grant
	Name, Key string
	Nodes     []string
}
type Client struct {
	receiptPath string
	copies      map[string]freshCopy
	ctx         context.Context
	scope       scope
	apps        *codexapps.Session
	sessionID   string
	taskID      string
}

func New(ctx context.Context, path string) (*Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Client{receiptPath: path + ".receipt", ctx: ctx, sessionID: os.Getenv("MULTICA_FIGMA_SESSION_ID"), taskID: os.Getenv("MULTICA_TASK_ID")}
	if c.sessionID != "" && uuid.Validate(c.sessionID) != nil {
		return nil, errors.New("expected an existing Figma session ID")
	}
	if json.Unmarshal(data, &c.scope) != nil || !filepath.IsAbs(c.scope.Codex) || (!c.scope.TaskFiles && len(c.scope.Files) == 0) || ((c.scope.Drafts || c.scope.TaskFiles) && (c.scope.Server == "" || c.scope.Workspace == "")) {
		return nil, errors.New("configure the Codex executable, allowed Figma files and draft workspace")
	}
	return c, nil
}

func (c *Client) Close() {
	if c.apps != nil {
		c.apps.Close()
		c.apps = nil
	}
}

func (c *Client) connect(file string) error {
	if taskID := os.Getenv("MULTICA_TASK_ID"); c.taskID != taskID {
		c.Close()
		c.taskID, c.sessionID = taskID, ""
		c.copies = nil
	}
	if c.apps != nil {
		return nil
	}
	apps, err := codexapps.Open(c.ctx, c.scope.Codex)
	if err != nil {
		return err
	}
	c.apps = apps
	if c.sessionID != "" {
		return nil
	}
	var session struct{ SessionID string }
	response, err := apps.Call("figma.create_session", map[string]any{"fileKey": file, "description": "Inspect source designs and review editable drafts for a Multica task."})
	if err != nil || response.IsError || len(response.Content) == 0 || json.Unmarshal([]byte(response.Content[0].Text), &session) != nil || uuid.Validate(session.SessionID) != nil {
		c.Close()
		return errors.New("could not open a Figma session; check the private connection")
	}
	c.sessionID = session.SessionID
	return nil
}

type grant struct {
	SamePage    bool   `json:"same_page"`
	Identifier  string `json:"identifier"`
	SourcePage  string `json:"source_page"`
	SourceFrame string `json:"source_frame"`
	File        string `json:"file"`
	Page        string `json:"page"`
	Issue       string `json:"issue"`
	Version     int64  `json:"version"`
	Revision    int64  `json:"revision"`
}

func (c *Client) canReadFile(file string) bool {
	if slices.Contains(c.scope.Files, file) {
		return true
	}
	token := os.Getenv("MULTICA_TOKEN")
	if !c.scope.TaskFiles || file == "" || !strings.HasPrefix(token, "mat_") || c.scope.Server != os.Getenv("MULTICA_SERVER_URL") || c.scope.Workspace != os.Getenv("MULTICA_WORKSPACE_ID") {
		return false
	}
	path := "/api/workbench/design-file"
	if c.scope.Drafts {
		path = "/api/workbench/draft"
	}
	var allowed struct{ File string }
	api := cli.NewAPIClient(c.scope.Server, c.scope.Workspace, token)
	return api.GetJSON(c.ctx, path, &allowed) == nil && allowed.File == file
}

func (c *Client) destination(file, node string) (grant, error) {
	var dest grant
	token := os.Getenv("MULTICA_TOKEN")
	if !c.scope.Drafts || !strings.HasPrefix(token, "mat_") || c.scope.Server != os.Getenv("MULTICA_SERVER_URL") || c.scope.Workspace != os.Getenv("MULTICA_WORKSPACE_ID") {
		return dest, errors.New("drafts require the assigned Multica design run")
	}
	api := cli.NewAPIClient(c.scope.Server, c.scope.Workspace, token)
	if err := api.GetJSON(c.ctx, "/api/workbench/draft", &dest); err != nil || dest.File != file || !nodePattern.MatchString(dest.Page) || dest.Version <= 0 || dest.Revision <= 0 || uuid.Validate(dest.Issue) != nil {
		return grant{}, errors.New("refresh the parent scope and check the current version, target and draft grant")
	}
	if dest.SamePage != (dest.Page == dest.SourcePage) || (dest.SamePage && dest.SourceFrame == "") || (dest.SourceFrame != "" && (dest.SourceFrame != node || !nodePattern.MatchString(dest.SourcePage))) {
		return grant{}, errors.New("use the exact source frame for the approved edition")
	}
	return dest, nil
}

type edit struct {
	Align      string            `json:"align,omitempty"`
	Node       string            `json:"node"`
	Text       *string           `json:"text,omitempty"`
	Visible    *bool             `json:"visible,omitempty"`
	Width      *float64          `json:"width,omitempty"`
	Height     *float64          `json:"height,omitempty"`
	X          *float64          `json:"x,omitempty"`
	Y          *float64          `json:"y,omitempty"`
	Duplicate  bool              `json:"duplicate,omitempty"`
	Into       string            `json:"into,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

type input struct {
	File   string `json:"file"`
	Node   string `json:"node"`
	Name   string `json:"name,omitempty"`
	Edits  []edit `json:"edits,omitempty"`
	Layout string `json:"layout,omitempty"`
}

func draftCode(dest grant, in input) (string, error) {
	return planCode(dest, in, false, "")
}

func copyKey(dest grant, in input) string {
	plan, _ := json.Marshal(in)
	return fmt.Sprintf("%s-%d-%x", dest.Issue, dest.Version, sha256.Sum256(plan))
}

func planCode(dest grant, in input, createOnly bool, editKey string) (string, error) {
	if createOnly && (!dest.SamePage || len(in.Edits) != 0 || editKey != "") {
		return "", errors.New("new copies take no edits")
	}
	if editKey != "" && (!dest.SamePage || in.Node == dest.SourceFrame || in.File != dest.File) {
		return "", errors.New("expected the new copy")
	}
	if dest.SamePage && editKey == "" && (dest.SourceFrame == "" || dest.SourceFrame != in.Node || dest.Page != dest.SourcePage || dest.File != in.File) {
		return "", errors.New("expected the approved source on this page")
	}
	if (!createOnly && len(in.Edits) == 0) || len(in.Edits) > 100 || len(in.Name) > 160 || strings.TrimSpace(in.Name) == "" {
		return "", errors.New("provide a short draft name and 1 to 100 changes")
	}
	for _, change := range in.Edits {
		if change.Align != "" {
			return "", errors.New("alignment requires an operator-approved label repair")
		}
		if !nodePattern.MatchString(change.Node) || (change.Into != "" && (!change.Duplicate || !nodePattern.MatchString(change.Into))) {
			return "", errors.New("use source layer IDs; only duplicates can be moved into another frame")
		}
		for key := range change.Properties {
			if key == "__proto__" || key == "constructor" || key == "prototype" {
				return "", errors.New("invalid instance property")
			}
		}
	}
	key := copyKey(dest, in)
	if editKey != "" {
		key = editKey
	}
	if createOnly {
		in.Edits = []edit{}
	}
	opts, _ := json.Marshal(map[string]any{"editingCopy": editKey != "", "page": dest.Page, "sourcePage": dest.SourcePage, "key": key, "plan": in, "samePage": dest.SamePage, "sourceFrame": dest.SourceFrame, "identifier": dest.Identifier})
	// Two encodings keep even unusual text strictly data, outside object
	// literal syntax. No fragment of the plan is interpreted as script.
	literal, _ := json.Marshal(string(opts))
	return compose + "\nreturn await createDraft(JSON.parse(" + string(literal) + "));", nil
}

// A layer ID is writable only when this same MCP process just received
// it from a successful clone for this exact task. No recovery by frame name.
func (c *Client) recoverCopy(id string) (freshCopy, bool) {
	if c.receiptPath == "" {
		return freshCopy{}, false
	}
	info, err := os.Lstat(c.receiptPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return freshCopy{}, false
	}
	data, err := os.ReadFile(c.receiptPath)
	var r copyReceipt
	if err != nil || json.Unmarshal(data, &r) != nil || id != r.ID || !r.Grant.SamePage || r.Grant.SourcePage != r.Grant.Page || r.Grant.SourceFrame == id || !nodePattern.MatchString(r.Grant.SourceFrame) || r.Key != copyKey(r.Grant, input{Node: r.Grant.SourceFrame, File: r.Grant.File, Name: r.Name}) {
		return freshCopy{}, false
	}
	f := freshCopy{Repair: r.Repair, Task: os.Getenv("MULTICA_TASK_ID"), Grant: r.Grant, Key: r.Key, Name: r.Name, Nodes: map[string]bool{}}
	for _, node := range r.Nodes {
		if node == r.Grant.SourceFrame || !nodePattern.MatchString(node) {
			return freshCopy{}, false
		}
		f.Nodes[node] = true
	}
	return f, f.Nodes[id]
}

func (c *Client) resolveCopy(in input) (freshCopy, error) {
	f, ok := c.copies[in.Node]
	if !ok {
		f, ok = c.recoverCopy(in.Node)
	}
	if !ok || f.Task == "" || f.Task != os.Getenv("MULTICA_TASK_ID") || f.Grant.File != in.File || in.Node == f.Grant.SourceFrame || !f.Nodes[in.Node] {
		return freshCopy{}, errors.New("use a new copy created in this task")
	}
	for _, e := range in.Edits {
		if !f.Nodes[e.Node] || e.Into != "" && !f.Nodes[e.Into] {
			return freshCopy{}, errors.New("edit only IDs returned by metadata for the new copy")
		}
	}
	return f, nil
}

func (c *Client) Call(name string, raw json.RawMessage) (any, error) {
	var in input
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 128<<10 || !json.Valid(raw) || dec.Decode(&in) != nil || !nodePattern.MatchString(in.Node) || !c.canReadFile(in.File) {
		return nil, errors.New("use an allowed Figma file and an exact node ID")
	}
	args := map[string]any{"fileKey": in.File, "nodeId": in.Node}
	var method string
	switch name {
	case "figma_metadata":
		method = "get_metadata"
	case "figma_context":
		method = "get_design_context"
		args["excludeScreenshot"] = true
	case "figma_screenshot":
		method = "get_screenshot"
		args["maxDimension"] = 1920
	case "figma_draft", "figma_create_copy", "figma_edit_copy", "figma_create_flow":
		if !c.scope.Drafts {
			return nil, errors.New("this connection is read-only")
		}
		method = "use_figma"
	default:
		return nil, errors.New("unsupported design operation")
	}
	if in.Layout != "" && name != "figma_create_flow" {
		return nil, errors.New("layout is for flow screens only")
	}
	var dest grant
	var copyInfo freshCopy
	sourceNode := in.Node
	if name == "figma_edit_copy" {
		f, err := c.resolveCopy(in)
		if err != nil {
			return nil, err
		}
		copyInfo = f
		sourceNode = f.Grant.SourceFrame
		in.Name = f.Name
	}
	if method == "use_figma" {
		// Fail before opening the connector if this is not an authorized run.
		if _, err := c.destination(in.File, sourceNode); err != nil {
			return nil, err
		}
	}
	if err := c.connect(in.File); err != nil {
		return nil, err
	}
	if method == "use_figma" {
		var err error
		dest, err = c.destination(in.File, sourceNode)
		if err != nil {
			return nil, err
		}
		if name == "figma_draft" && dest.SamePage {
			return nil, errors.New("use figma_create_copy first, then figma_edit_copy with only new node IDs")
		}
		if name == "figma_edit_copy" && (dest.File != copyInfo.Grant.File || dest.SourcePage != copyInfo.Grant.SourcePage || dest.Issue != copyInfo.Grant.Issue || dest.Version != copyInfo.Grant.Version || dest.Page != copyInfo.Grant.Page || dest.SourceFrame != copyInfo.Grant.SourceFrame) {
			return nil, errors.New("copy authorization changed")
		}
		var code string
		if name == "figma_create_flow" {
			code, err = flowCode(dest, in)
		} else if copyInfo.Repair != nil {
			code, err = copyInfo.Repair.code(dest, copyInfo, in)
		} else {
			code, err = planCode(dest, in, name == "figma_create_copy", copyInfo.Key)
		}
		if err != nil {
			return nil, err
		}
		args = map[string]any{"fileKey": in.File, "code": code, "skillNames": "figma-use,figma-generate-design", "description": "Create an editable copy on the approved draft page and check changed layers."}
		if name == "figma_create_flow" {
			args["description"] = "Create editable workflow screens on empty space on the authorized page, leaving existing designs intact."
		}
	} else if !c.apps.Tools["figma."+method].Annotations.ReadOnlyHint {
		return nil, errors.New("expected a read-only Figma tool")
	}
	if copyInfo.Repair != nil {
		args["description"] = "Right-align only the approved label on the returned design copy, preserving its text, size and right edge."
		if os.Rename(c.receiptPath, c.receiptPath+".claimed") != nil {
			return nil, errors.New("label correction already claimed")
		}
	}
	args["sessionId"] = c.sessionID
	res, err := c.apps.Call("figma."+method, args)
	if err != nil || res.IsError {
		c.Close()
		if res.IsError && len(res.Content) > 0 {
			detail := strings.SplitN(res.Content[0].Text, "\n", 2)[0]
			if strings.HasPrefix(detail, "Error: ") && len(detail) < 240 && !strings.Contains(detail, "://") {
				return nil, fmt.Errorf("Figma operation unconfirmed; inspect the destination before retrying. %s", detail)
			}
		}
		return nil, errors.New("Figma operation unconfirmed; inspect the destination before retrying")
	}
	var parts []string
	for _, part := range res.Content {
		if part.Type == "text" {
			parts = append(parts, part.Text)
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("missing Figma response; inspect the destination before retrying")
	}
	rawResult := strings.Join(parts, "\n")
	if name == "figma_create_copy" {
		var result struct {
			ID, Source, Page string
			Reused           bool
			Created          []string `json:"createdNodeIds"`
		}
		if json.Unmarshal([]byte(rawResult), &result) != nil || !nodePattern.MatchString(result.ID) {
			return nil, errors.New("inspect the new frame before retrying")
		}
		if !result.Reused && result.Source == in.Node && result.Page == dest.Page && result.ID != in.Node && slices.Contains(result.Created, result.ID) {
			if c.copies == nil {
				c.copies = map[string]freshCopy{}
			}
			f := freshCopy{Task: c.taskID, Grant: dest, Key: copyKey(dest, in), Name: in.Name, Nodes: map[string]bool{}}
			for _, n := range result.Created {
				f.Nodes[n] = true
			}
			c.copies[result.ID] = f
		}
		return map[string]any{"id": result.ID, "page": result.Page, "reused": result.Reused, "editable": c.copies[result.ID].Task != ""}, nil
	}
	if name == "figma_edit_copy" {
		if _, local := c.copies[in.Node]; !local && c.receiptPath != "" && copyInfo.Repair == nil {
			_ = os.Rename(c.receiptPath, c.receiptPath+".used")
		}
		delete(c.copies, in.Node)
	}
	return rawResult, nil
}
