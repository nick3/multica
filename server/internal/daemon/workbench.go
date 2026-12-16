package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/yunxiao"
)

type intakeRoute struct {
	Project  string `json:"project_id"`
	Dispatch bool   `json:"dispatch"`
}

type trackedAssignment struct {
	Space        string `json:"space"`
	Project      string `json:"project_id"`
	Availability string `json:"availability"`
}

type intakePlan struct {
	Tracked  map[string]trackedAssignment `json:"tracked"`
	Pilot    string                       `json:"autopilot_id"`
	Dispatch bool                         `json:"auto_dispatch"`
	Routes   map[string]intakeRoute       `json:"routes"`
	Known    map[string]int64             `json:"known"`
}

// A daemon must be explicitly configured for this one automation. Keep the
// read-only connection local: a remote task cannot supply an executable or a
// file path for the daemon to open. Removing the agent's MCP binding stops it.
func intakeScope(raw json.RawMessage, executable, scopePath string) (yunxiao.Scope, error) {
	var config struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &config) != nil || !filepath.IsAbs(scopePath) {
		return yunxiao.Scope{}, errors.New("check the local intake configuration")
	}
	server := config.Servers["yunxiao_read"]
	if server.Command != executable || !slices.Equal(server.Args, []string{"mcp", "yunxiao", "--scope", scopePath}) {
		return yunxiao.Scope{}, errors.New("enable the configured yunxiao_read MCP on the intake agent")
	}
	return yunxiao.LoadScope(scopePath)
}

func (d *Daemon) scanWorkbench(ctx context.Context, task Task) (string, bool, error) {
	if task.IssueID != "" || task.AutopilotRunID == "" || task.Agent == nil || task.WorkspaceID != os.Getenv("MULTICA_WORKBENCH_WORKSPACE") || task.AgentID != os.Getenv("MULTICA_WORKBENCH_DIRECTOR") {
		return "", false, errors.New("unexpected workbench task or agent")
	}
	token, err := taskScopedAuthToken(task)
	if err != nil {
		return "", false, err
	}
	api := cli.NewAPIClient(d.cfg.ServerBaseURL, task.WorkspaceID, token)
	var plan intakePlan
	if err := api.GetJSON(ctx, "/api/workbench/intake", &plan); err != nil {
		return "", false, fmt.Errorf("get intake scope: %w", err)
	}
	if plan.Pilot != task.AutopilotID || plan.Known == nil || plan.Tracked == nil {
		return "", false, errors.New("unexpected intake automation")
	}
	executable, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	scope, err := intakeScope(task.Agent.McpConfig, executable, os.Getenv("MULTICA_WORKBENCH_SCOPE"))
	if err != nil {
		return "", false, err
	}
	for space := range scope.Spaces {
		if plan.Routes[scope.Organization+"/"+space].Project == "" {
			return "", false, errors.New("check project visibility and intake routes")
		}
	}
	reader := yunxiao.Client{Scope: scope, Context: ctx}
	defer reader.Close()
	assignments, err := reader.Scan(ctx)
	if err != nil {
		return "", false, err
	}
	return reconcileAssignments(ctx, api, plan, scope, assignments)
}

// Only new, open work in an enabled destination needs the model. Everything
// else is deterministic. Do not close issues on absence or reassign known work.
func reconcileAssignments(ctx context.Context, api *cli.APIClient, plan intakePlan, scope yunxiao.Scope, all map[string][]yunxiao.Brief) (string, bool, error) {
	var report []string
	var candidates []string
	unseen := maps.Clone(plan.Tracked)
	for _, space := range slices.Sorted(maps.Keys(all)) {
		route := plan.Routes[scope.Organization+"/"+space]
		open, received, updates := 0, 0, 0
		for _, item := range all[space] {
			key := scope.Organization + "/" + item.Item
			last, known := plan.Known[key]
			prior, active := plan.Tracked[key]
			delete(unseen, key)
			if !item.Closed {
				open++
			}
			availability := "open"
			if item.Closed {
				availability = "closed"
			}
			if item.Closed && !known || last > item.Updated || last == item.Updated && (!active || availability == prior.Availability) {
				continue
			}
			if !known && plan.Dispatch && route.Dispatch {
				candidates = append(candidates, space+"/"+item.Item)
				continue
			}
			body := map[string]any{
				"organization": scope.Organization, "space": space, "item": item.Item, "updated": item.Updated,
				"project_id": route.Project, "title": item.Code + " · " + item.Title, "dispatch": false,
				"description": fmt.Sprintf("[%s](%s) · %s · %s · %s · %s", item.Code, item.URL, scope.Spaces[space], item.Category, item.Status, time.UnixMilli(item.Updated).UTC().Format(time.RFC3339)),
			}
			if active {
				body["project_id"] = prior.Project
				body["availability"] = availability
			}
			if err := postAssignment(ctx, api, body); err != nil {
				return "", false, fmt.Errorf("intake %s: %w", item.Code, err)
			}
			if known {
				updates++
			} else {
				received++
			}
		}
		report = append(report, fmt.Sprintf("- %s · 读取 %d 项，开放 %d 项，新增收件 %d 项，来源更新 %d 项", scope.Spaces[space], len(all[space]), open, received, updates))
	}
	// Only mark an assignment missing after the entire project was read.
	// Never infer completion or reassignment from a missing search result.
	missing := 0
	for key, prior := range unseen {
		item, matches := strings.CutPrefix(key, scope.Organization+"/")
		if _, scanned := all[prior.Space]; !matches || !scanned {
			continue
		}
		missing++
		if prior.Availability == "missing" {
			continue
		}
		err := postAssignment(ctx, api, map[string]any{
			"organization": scope.Organization, "space": prior.Space, "item": item,
			"project_id": prior.Project, "updated": plan.Known[key], "availability": "missing",
		})
		if err != nil {
			return "", false, fmt.Errorf("flag missing assignment: %w", err)
		}
	}
	if missing > 0 {
		report = append(report, fmt.Sprintf("有 %d 项未出现在本次指派清单，已暂停交接，请在工作台核对。", missing))
	}
	if len(candidates) > 0 {
		report = append(report, "已完成分页巡检。仅针对以下新任务调用 yunxiao_read_assignment 核对详情，按自动化说明分派或收件。其余任务已处理。", strings.Join(candidates, "\n"))
	}
	return strings.Join(report, "\n"), len(candidates) > 0, nil
}

func postAssignment(ctx context.Context, api *cli.APIClient, body map[string]any) error {
	var result struct{ ID string }
	if err := api.PostJSON(ctx, "/api/workbench/intake", body, &result); err != nil {
		return err
	}
	if result.ID == "" {
		return errors.New("missing intake acknowledgement")
	}
	return nil
}
