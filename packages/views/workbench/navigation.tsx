"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { workbenchBoardOptions, type WorkbenchBoard } from "@multica/core/workbench";
import { Activity, Columns3, ImageIcon, ListChecks, Send } from "@multica/ui/icons";
import { useT } from "../i18n";
import { PanelCount, PanelLink, PanelList, PanelSection } from "../layout/panel-nav";
import { useNavigation } from "../navigation";
import { useWorkbenchAccess } from "./access";

export const views = ["focus", "board", "review", "delivery", "activity"] as const;
export type WorkbenchView = (typeof views)[number];
export const viewIcons = {
  focus: ListChecks,
  board: Columns3,
  review: ImageIcon,
  delivery: Send,
  activity: Activity,
};

export function useWorkbenchView() {
  const { searchParams } = useNavigation();
  return views.find((view) => view === searchParams.get("view")) ?? "focus";
}

export function useBoard(wsId: string, enabled: boolean) {
  return useQuery({
    ...workbenchBoardOptions(wsId),
    enabled,
    refetchInterval: (query) => (query.state.data?.snapshot.sending ? 2_000 : 20_000),
  });
}

export function focusCount({ cards, standalone }: WorkbenchBoard["snapshot"]) {
  return cards.filter((item) => item.needs).length + standalone;
}

export function WorkbenchLinks() {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const { pathname } = useNavigation();
  const view = useWorkbenchView();
  const access = useWorkbenchAccess();
  const enabled = access.available && access.data?.enabled === true;
  const { data } = useBoard(access.wsId, enabled);
  if (!enabled) return null;
  const snapshot = data?.snapshot;
  return (
    <PanelSection label={t(($) => $.workbench.title)}>
      <PanelList>
        {views.map((key) => {
          const Icon = viewIcons[key];
          const count =
            snapshot && key === "focus" ? focusCount(snapshot) : key === "delivery" ? snapshot?.deliveryCount : 0;
          return (
            <PanelLink
              key={key}
              href={paths.workbench(key)}
              active={pathname === paths.workbench() && view === key}
              label={t(($) => $.workbench[key])}
              icon={<Icon />}
              trailing={<PanelCount value={count ?? 0} />}
            />
          );
        })}
      </PanelList>
    </PanelSection>
  );
}
