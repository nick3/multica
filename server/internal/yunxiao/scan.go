package yunxiao

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

const projectsPerPage = 200

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ProjectPage struct {
	Organization string    `json:"organization"`
	Projects     []Project `json:"projects"`
	Page         int       `json:"page"`
	HasMore      bool      `json:"has_more"`
}

// search_projects returns an array without a total. A full page always
// requires probing the next one, including at exact page boundaries.
func (c *Client) projects(page int) (ProjectPage, error) {
	var items []Project
	args := map[string]any{"organizationId": c.Scope.Organization, "page": page, "perPage": projectsPerPage}
	if err := c.connection.read("search_projects", args, &items); err != nil {
		return ProjectPage{}, err
	}
	if items == nil || len(items) > projectsPerPage {
		return ProjectPage{}, errors.New("invalid project list")
	}
	for _, item := range items {
		if !itemID.MatchString(item.ID) || strings.TrimSpace(item.Name) == "" {
			return ProjectPage{}, errors.New("missing project ID or name")
		}
	}
	return ProjectPage{Organization: c.Scope.Organization, Projects: items, Page: page, HasMore: len(items) == projectsPerPage}, nil
}

func (c *Client) discover(ctx context.Context) (map[string]string, error) {
	spaces := map[string]string{}
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := c.projects(page)
		if err != nil {
			return nil, err
		}
		for _, project := range batch.Projects {
			if _, ok := spaces[project.ID]; ok {
				return nil, errors.New("project repeated across pages; refresh the directory")
			}
			spaces[project.ID] = project.Name
		}
		if !batch.HasMore {
			break
		}
	}
	if len(spaces) == 0 {
		return nil, errors.New("no visible projects; verify access to the organization")
	}
	return spaces, nil
}

// A project contributes either a complete page set or no data. A permission
// failure in one school must never imply that all its assignments disappeared.
func (c *Client) scanProject(ctx context.Context, space string) ([]Brief, error) {
	if c.connection == nil {
		if err := c.verifyAccount(); err != nil {
			return nil, err
		}
	}
	total := -1
	var items []Brief
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := c.list(arguments{Space: space, Page: page})
		if err != nil {
			return nil, err
		}
		if total >= 0 && total != batch.Total {
			return nil, errors.New("assignment count changed during scan; retry")
		}
		total = batch.Total
		items = append(items, batch.Items...)
		if !batch.HasMore {
			break
		}
	}
	if len(items) != total {
		return nil, errors.New("incomplete assignment list; retry")
	}
	return items, nil
}

type Snapshot struct {
	Spaces map[string]string
	Items  map[string][]Brief
	Failed []string
}

// Scan refreshes the directory on every scheduled run. Each worker has its
// own checked account and serial MCP session; a session cannot multiplex RPCs.
func (c *Client) Scan(ctx context.Context) (*Snapshot, error) {
	if c.Scope.TaskProject != "" {
		return nil, errors.New("product managers can only read the assigned item")
	}
	if err := c.verifyAccount(); err != nil {
		return nil, err
	}
	spaces := c.Scope.Spaces
	if c.Scope.AllProjects {
		var err error
		spaces, err = c.discover(ctx)
		if err != nil {
			return nil, err
		}
	}
	ids := slices.Sorted(maps.Keys(spaces))
	type result struct {
		items []Brief
		err   error
	}
	rows := make([]result, len(ids))
	workers := 1
	if c.Scope.AllProjects && len(ids) > 12 {
		workers = 3
	}
	var group sync.WaitGroup
	for n := range workers {
		group.Go(func() {
			client := c
			if n != 0 {
				client = &Client{Scope: c.Scope, Context: ctx, direct: c.direct}
				defer client.Close()
			}
			for i := n; i < len(ids) && ctx.Err() == nil; i += workers {
				batch, err := client.scanProject(ctx, ids[i])
				if err != nil && c.Scope.AllProjects && ctx.Err() == nil {
					client.Close()
					batch, err = client.scanProject(ctx, ids[i])
				}
				if err != nil {
					client.Close()
				}
				rows[i] = result{batch, err}
			}
		})
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot := &Snapshot{Spaces: spaces, Items: make(map[string][]Brief)}
	seen := map[string]bool{}
	for i, row := range rows {
		space := ids[i]
		if row.err != nil {
			if !c.Scope.AllProjects {
				return nil, fmt.Errorf("%s: %w", spaces[space], row.err)
			}
			snapshot.Failed = append(snapshot.Failed, spaces[space])
			continue
		}
		for _, item := range row.items {
			if seen[item.Item] {
				return nil, errors.New("assignment repeated across pages or projects; retry")
			}
			seen[item.Item] = true
		}
		snapshot.Items[space] = row.items
	}
	if len(snapshot.Items) == 0 {
		return nil, errors.New("no complete project scans; verify the Yunxiao connection")
	}
	return snapshot, nil
}
