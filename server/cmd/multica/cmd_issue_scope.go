package main

import (
	"fmt"
	"os"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use: "scope <issue>", Short: "Record the product lead's edition decision for a workbench request", Args: cobra.ExactArgs(1), RunE: runIssueScope,
	}
	f := cmd.Flags()
	f.String("edition", "", "standard or school")
	f.String("school", "", "Full school name for the school edition only")
	f.String("reason", "", "Product rationale and reusable or school-specific rules")
	f.String("page", "", "Source Figma page link for UI work")
	f.String("frame", "", "Top-level source frame link on that page")
	f.Int64("version", 0, "Source version in Unix milliseconds")
	f.Int64("revision", 0, "Current issue revision")
	for _, key := range []string{"edition", "reason", "version", "revision"} {
		_ = cmd.MarkFlagRequired(key)
	}
	cmd.MarkFlagsRequiredTogether("page", "frame")
	addWorkbenchIssueCommand(cmd)
}

func runIssueScope(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	body := map[string]any{"id": args[0]}
	for _, name := range []string{"edition", "school", "reason", "page", "frame"} {
		body[name], _ = cmd.Flags().GetString(name)
	}
	for _, name := range []string{"version", "revision"} {
		body[name], _ = cmd.Flags().GetInt64(name)
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/workbench/scope", body, &result); err != nil {
		return fmt.Errorf("record product scope: %w", err)
	}
	return cli.PrintJSON(os.Stdout, result)
}
