// Package figmadraft exposes scoped Figma reads and a single declarative
// design operation. It never executes JavaScript supplied by an agent.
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

type Client struct {
	ctx       context.Context
	scope     scope
	apps      *codexapps.Session
	sessionID string
	taskID    string
}

func New(ctx context.Context, path string) (*Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Client{ctx: ctx, sessionID: os.Getenv("MULTICA_FIGMA_SESSION_ID"), taskID: os.Getenv("MULTICA_TASK_ID")}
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
		return grant{}, errors.New("ask the owner to select a draft page on the latest parent request")
	}
	if dest.SourceFrame != "" && (dest.SourceFrame != node || !nodePattern.MatchString(dest.SourcePage) || dest.SourcePage == dest.Page) {
		return grant{}, errors.New("use the exact source frame for the approved edition")
	}
	return dest, nil
}

type edit struct {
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
	File  string `json:"file"`
	Node  string `json:"node"`
	Name  string `json:"name,omitempty"`
	Edits []edit `json:"edits,omitempty"`
}

func draftCode(dest grant, in input) (string, error) {
	if len(in.Edits) == 0 || len(in.Edits) > 100 || len(in.Name) > 160 || strings.TrimSpace(in.Name) == "" {
		return "", errors.New("provide a short draft name and 1 to 100 changes")
	}
	for _, change := range in.Edits {
		if !nodePattern.MatchString(change.Node) || (change.Into != "" && (!change.Duplicate || !nodePattern.MatchString(change.Into))) {
			return "", errors.New("use source layer IDs; only duplicates can be moved into another frame")
		}
		for key := range change.Properties {
			if key == "__proto__" || key == "constructor" || key == "prototype" {
				return "", errors.New("invalid instance property")
			}
		}
	}
	plan, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("%s-%d-%x", dest.Issue, dest.Version, sha256.Sum256(plan))
	opts, _ := json.Marshal(map[string]any{"page": dest.Page, "sourcePage": dest.SourcePage, "key": key, "plan": in})
	// Two encodings keep even unusual text strictly data, outside object
	// literal syntax. No fragment of the plan is interpreted as script.
	literal, _ := json.Marshal(string(opts))
	return compose + "\nreturn await createDraft(JSON.parse(" + string(literal) + "));", nil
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
	case "figma_draft":
		if !c.scope.Drafts {
			return nil, errors.New("this connection is read-only")
		}
		method = "use_figma"
	default:
		return nil, errors.New("unsupported design operation")
	}
	if method == "use_figma" {
		// Fail before opening the connector if this is not an authorized run.
		if _, err := c.destination(in.File, in.Node); err != nil {
			return nil, err
		}
	}
	if err := c.connect(in.File); err != nil {
		return nil, err
	}
	if method == "use_figma" {
		dest, err := c.destination(in.File, in.Node)
		if err != nil {
			return nil, err
		}
		code, err := draftCode(dest, in)
		if err != nil {
			return nil, err
		}
		args = map[string]any{"fileKey": in.File, "code": code, "skillNames": "figma-use,figma-generate-design", "description": "Create an editable copy on the approved draft page and check changed layers."}
	} else if !c.apps.Tools["figma."+method].Annotations.ReadOnlyHint {
		return nil, errors.New("expected a read-only Figma tool")
	}
	args["sessionId"] = c.sessionID
	res, err := c.apps.Call("figma."+method, args)
	if err != nil || res.IsError {
		c.Close()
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
	return strings.Join(parts, "\n"), nil
}
