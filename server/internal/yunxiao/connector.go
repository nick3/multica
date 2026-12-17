// Package yunxiao exposes a narrow, read-only view of the signed-in user's
// assignments. Codex is used as an MCP client only. No model turn is started.
package yunxiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/codexapps"
)

type Scope struct {
	Proposals    bool              `json:"proposals,omitempty"`
	Codex        string            `json:"codex"`
	Organization string            `json:"organization"`
	Account      string            `json:"account"`
	Spaces       map[string]string `json:"spaces"`
	AllProjects  bool              `json:"all_projects"`
	ReadRelated  bool              `json:"read_related"`
	TaskProject  string            `json:"task_project"`
	Workspace    string            `json:"workspace"`
	Server       string            `json:"server"`
}

func LoadScope(path string) (Scope, error) {
	var scope Scope
	data, err := os.ReadFile(path)
	if err != nil {
		return scope, err
	}
	if json.Unmarshal(data, &scope) != nil || !itemID.MatchString(scope.Organization) {
		return scope, errors.New("invalid Yunxiao organization")
	}
	serverOnly := scope.Codex == "" && scope.Account == "" && (scope.TaskProject != "" || scope.AllProjects)
	if !serverOnly && (!filepath.IsAbs(scope.Codex) || scope.Account == "") {
		return scope, errors.New("configure the Codex executable, organization and account")
	}
	switch {
	case scope.ReadRelated && !scope.AllProjects:
		return scope, errors.New("related context requires the director's project discovery scope")
	case scope.TaskProject != "":
		if scope.AllProjects || len(scope.Spaces) > 0 || scope.Workspace == "" || scope.Server == "" {
			return scope, errors.New("select only the assigned product and its workspace")
		}
	case scope.AllProjects == (len(scope.Spaces) > 0):
		return scope, errors.New("choose either project discovery or specific projects")
	}
	for id, name := range scope.Spaces {
		if id == "" || name == "" {
			return scope, errors.New("each project requires an ID and name")
		}
	}
	return scope, nil
}

type connector struct {
	session *codexapps.Session
	prefix  string
}

func (c *connector) close() { c.session.Close() }

func openConnector(ctx context.Context, scope Scope) (*connector, error) {
	s, err := codexapps.Open(ctx, scope.Codex)
	if err != nil {
		return nil, err
	}
	c := &connector{session: s}
	if err := c.checkTools(); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *connector) checkTools() error {
	for name := range c.session.Tools {
		prefix, ok := strings.CutSuffix(name, ".yunxiao_connection_status")
		if !ok {
			continue
		}
		if c.prefix != "" {
			return errors.New("multiple Yunxiao connections found; select one in Codex")
		}
		c.prefix = prefix
		for _, method := range []string{"get_current_user", "search_workitems", "get_work_item", "list_work_item_comments"} {
			if !c.session.Tools[prefix+"."+method].Annotations.ReadOnlyHint {
				return fmt.Errorf("read-only tool %s unavailable", method)
			}
		}
	}
	if c.prefix == "" {
		return errors.New("sign in to the Yunxiao connector in Codex")
	}
	return nil
}

func (c *connector) read(method string, args map[string]any, dest any) error {
	switch method {
	case "get_current_user", "search_projects", "search_workitems", "get_work_item", "list_work_item_comments", "list_workitem_activities":
		annotations := c.session.Tools[c.prefix+"."+method].Annotations
		if !annotations.ReadOnlyHint || annotations.DestructiveHint {
			return errors.New("a read-only Yunxiao connection is required")
		}
	default:
		return errors.New("unsupported read operation")
	}
	data, err := c.session.Call(c.prefix+"."+method, args)
	if err != nil {
		return err
	}
	var text strings.Builder
	for _, part := range data.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	if data.IsError || json.Unmarshal([]byte(text.String()), dest) != nil {
		return fmt.Errorf("Yunxiao %s failed; verify project access and retry", method)
	}
	return nil
}
