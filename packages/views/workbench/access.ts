import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { useFeatureEnabled } from "@multica/core/config";
import { PERSONAL_WORKBENCH_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import { workbenchAccessOptions } from "@multica/core/workbench";

export function useWorkbenchAccess() {
  const wsId = useCurrentWorkspace()?.id ?? "";
  const userId = useAuthStore((state) => state.user?.id) ?? "";
  const available = useFeatureEnabled(PERSONAL_WORKBENCH_FLAG, false);
  const access = useQuery({
    ...workbenchAccessOptions(wsId, userId),
    enabled: available && !!wsId && !!userId,
  });
  return { wsId, userId, available, ...access };
}
