"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { groupWork, workbenchBoardOptions } from "@multica/core/workbench";
import { Columns3, ListChecks, Users } from "@multica/ui/icons";
import { useT } from "../i18n";
import { PanelCount, PanelLink, PanelList, PanelSection } from "../layout/panel-nav";
import { useNavigation } from "../navigation";
import { useWorkbenchAccess } from "./access";

export const views = ["focus", "board", "team"] as const;
export type WorkbenchView = (typeof views)[number];
export const viewIcons = { focus: ListChecks, board: Columns3, team: Users };
export function useWorkbenchView() {
  const { searchParams } = useNavigation();
  return views.find((v) => v === searchParams.get("view")) ?? "focus";
}
export function useBoard(access: ReturnType<typeof useWorkbenchAccess>) {
  const enabled = access.available && access.data?.enabled === true;
  return useQuery({
    ...workbenchBoardOptions(access.wsId, access.userId),
    enabled,
    refetchInterval: 15_000,
  });
}

export function WorkbenchLinks() {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const { pathname } = useNavigation();
  const view = useWorkbenchView();
  const access = useWorkbenchAccess();
  const { data } = useBoard(access);
  if (!access.available || !access.data?.enabled) return null;
  const count = data ? groupWork(data).filter((row) => row.lane === "waiting").length : 0;
  return (
    <PanelSection label={t(($) => $.workbench.title)}>
      <PanelList>
        {views.map((key) => {
          const Icon = viewIcons[key];
          return (
            <PanelLink
              key={key}
              href={paths.workbench(key)}
              active={pathname === paths.workbench() && view === key}
              label={t(($) => $.workbench[key])}
              icon={<Icon />}
              trailing={key === "focus" ? <PanelCount value={count} /> : undefined}
            />
          );
        })}
      </PanelList>
    </PanelSection>
  );
}
