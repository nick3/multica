package yunxiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Scan uses the same implementation and scope as the two stdio MCP tools.
// Validate the whole snapshot before starting any writes. The caller owns
// the schedule and can safely retry a partially acknowledged intake.
func (c *Client) Scan(ctx context.Context) (map[string][]Brief, error) {
	seen := map[string]bool{}
	result := map[string][]Brief{}
	for _, space := range slices.Sorted(maps.Keys(c.Scope.Spaces)) {
		total := -1
		for page := 1; ; page++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			args, _ := json.Marshal(arguments{Space: space, Page: page})
			response, err := c.Call(ListTool, args)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.Scope.Spaces[space], err)
			}
			batch, ok := response.(Page)
			if !ok || (total >= 0 && total != batch.Total) {
				return nil, errors.New("assignment count changed during scan; retry")
			}
			total = batch.Total
			for _, item := range batch.Items {
				if seen[item.Item] {
					return nil, errors.New("assignment repeated across pages; retry")
				}
				seen[item.Item] = true
			}
			result[space] = append(result[space], batch.Items...)
			if !batch.HasMore {
				break
			}
		}
		if len(result[space]) != total {
			return nil, errors.New("incomplete assignment list; retry")
		}
	}
	return result, nil
}
