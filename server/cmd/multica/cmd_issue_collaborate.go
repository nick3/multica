package main

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "collaborate <issue> [ask|reply|plan|launch|deliver|report]",
		Short: "Read or advance a workbench discussion across products",
		Long: "Read the current version, revision, product IDs, thread and deliveries with no action. " +
			"Ask one product at a time. Reply with a position and any questions. Plan with one --work per participating project. " +
			"A dispute waits for the owner's decision in the workbench. A final plan starts product tasks, launch retries missing assignments. " +
			"Deliver on the product task and report on the main request. All writes require --version and --revision.",
		Args: cobra.RangeArgs(1, 2), RunE: runIssueCollaborate,
	}
	flags := cmd.Flags()
	flags.String("project", "", "Project ID to ask")
	flags.String("message", "", "Question, reply, delivery evidence or final report, without mentions")
	flags.String("position", "", "Reply with agree, question or disagree")
	flags.String("consensus", "", "Agreed behavior and boundaries")
	flags.String("dependencies", "", "Cross-product dependencies and order of delivery")
	flags.String("acceptance", "", "Shared acceptance conditions")
	flags.String("dispute", "", "Unresolved choice, options and impact requiring the owner's decision")
	flags.StringArray("work", nil, "One short project-id=task title per product, including the lead")
	flags.Int64("version", 0, "Current source version")
	flags.Int64("revision", 0, "Current revision of the issue being acted on")
	addWorkbenchIssueCommand(cmd)
}

func runIssueCollaborate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	const path = "/api/workbench/collaboration"
	var result map[string]any
	if len(args) == 1 {
		if err := client.GetJSON(ctx, path+"?id="+url.QueryEscape(args[0]), &result); err != nil {
			return err
		}
		return cli.PrintJSON(os.Stdout, result)
	}
	body := map[string]any{"id": args[0], "action": args[1]}
	flags := cmd.Flags()
	for _, name := range []string{"version", "revision"} {
		n, _ := flags.GetInt64(name)
		if n <= 0 {
			return fmt.Errorf("read the current --%s before writing", name)
		}
		body[name] = n
	}
	switch args[1] {
	case "ask", "reply", "deliver", "report":
		body["project_id"], _ = flags.GetString("project")
		body["position"], _ = flags.GetString("position")
		body["message"], _ = flags.GetString("message")
	case "plan":
		for _, name := range []string{"consensus", "dependencies", "acceptance", "dispute"} {
			body[name], _ = flags.GetString(name)
		}
		pairs, _ := flags.GetStringArray("work")
		work := map[string]string{}
		for _, pair := range pairs {
			project, title, ok := strings.Cut(pair, "=")
			if !ok || project == "" || strings.TrimSpace(title) == "" || work[project] != "" {
				return fmt.Errorf("supply a unique --work project-id=title for each product")
			}
			work[project] = title
		}
		body["work"] = work
	case "launch":
	default:
		return fmt.Errorf("unknown collaboration action %q", args[1])
	}
	if err := client.PostJSON(ctx, path, body, &result); err != nil {
		return fmt.Errorf("advance collaboration: %w", err)
	}
	return cli.PrintJSON(os.Stdout, result)
}
