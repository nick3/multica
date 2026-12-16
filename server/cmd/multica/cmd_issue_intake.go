package main

import (
	"context"
	"fmt"
	"os"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

// Workbench commands always return JSON. Accept the same explicit format
// used by the rest of the issue CLI and reject other formats before a write.
func addWorkbenchIssueCommand(cmd *cobra.Command) {
	cmd.Flags().Func("output", "Output format (json only)", func(format string) error {
		if format != "json" {
			return fmt.Errorf("expected --output json")
		}
		return nil
	})
	issueCmd.AddCommand(cmd)
}

// Intake deliberately uses a separate endpoint. An older server must reject
// it instead of silently treating a retry as an ordinary create.
func init() {
	cmd := &cobra.Command{
		Use: "intake", Short: "Import one external issue from a configured workbench automation", Args: cobra.NoArgs,
		RunE: runIssueIntake,
	}
	f := cmd.Flags()
	f.String("organization", "", "Stable source organization ID")
	f.String("space", "", "Stable source project ID")
	f.String("space-name", "", "Source project name from the directory")
	f.String("item", "", "Stable external item ID (not its display number)")
	f.Int64("updated", 0, "Source update time in Unix milliseconds")
	f.String("project", "", "Destination private project UUID")
	f.String("title", "", "Issue title")
	f.String("description", "", "Source details and reference links")
	f.Bool("description-stdin", false, "Read source details from stdin")
	f.String("description-file", "", "Read source details from a UTF-8 file in the working directory")
	f.Bool("dispatch", false, "Enter the project's in-progress handoff on first import (default: backlog)")
	for _, name := range []string{"organization", "space", "item", "updated", "project", "title"} {
		_ = cmd.MarkFlagRequired(name)
	}
	addWorkbenchIssueCommand(cmd)
}

func runIssueIntake(cmd *cobra.Command, _ []string) error {
	desc, _, err := resolveTextFlag(cmd, "description")
	if err != nil {
		return err
	}
	fields := cmd.Flags()
	org, _ := fields.GetString("organization")
	space, _ := fields.GetString("space")
	spaceName, _ := fields.GetString("space-name")
	item, _ := fields.GetString("item")
	updated, _ := fields.GetInt64("updated")
	project, _ := fields.GetString("project")
	title, _ := fields.GetString("title")
	dispatch, _ := fields.GetBool("dispatch")
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cli.APITimeout())
	defer cancel()
	body := map[string]any{
		"organization": org, "space": space, "space_name": spaceName, "item": item, "updated": updated,
		"project_id": project, "title": title, "description": desc, "dispatch": dispatch,
	}
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/workbench/intake", body, &result); err != nil {
		return fmt.Errorf("intake: %w", err)
	}
	return cli.PrintJSON(os.Stdout, result)
}
