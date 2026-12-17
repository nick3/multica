package main

import (
	"fmt"
	"net/url"
	"os"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use: "memory", Short: "Find product references or record a lesson for the current assignment", Args: cobra.NoArgs, RunE: runIssueMemory,
	}
	f := cmd.Flags()
	f.String("query", "", "Search terms instead of the current issue title and description")
	f.String("lesson", "", "Reusable product suggestion for this edition")
	f.String("pending", "", "Remaining uncertainty to verify before reuse")
	f.Int64("version", 0, "Current source version")
	f.Int64("revision", 0, "Current product issue revision")
	cmd.MarkFlagsMutuallyExclusive("query", "lesson")
	cmd.MarkFlagsRequiredTogether("lesson", "version", "revision")
	addWorkbenchIssueCommand(cmd)
}

func runIssueMemory(cmd *cobra.Command, _ []string) error {
	f := cmd.Flags()
	if f.Changed("pending") && !f.Changed("lesson") {
		return fmt.Errorf("include --lesson when recording --pending")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	const path = "/api/workbench/memory"
	var result map[string]any
	if f.Changed("lesson") {
		body := map[string]any{}
		for _, name := range []string{"lesson", "pending"} {
			body[name], _ = f.GetString(name)
		}
		for _, name := range []string{"version", "revision"} {
			body[name], _ = f.GetInt64(name)
		}
		err = client.PostJSON(ctx, path, body, &result)
	} else {
		query, _ := f.GetString("query")
		err = client.GetJSON(ctx, path+"?query="+url.QueryEscape(query), &result)
	}
	if err != nil {
		return fmt.Errorf("product memory: %w", err)
	}
	return cli.PrintJSON(os.Stdout, result)
}
