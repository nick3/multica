import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { YunxiaoConnection } from "./yunxiao-connection";

const request = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { request } }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: () => "owner" }));
vi.mock("../i18n", () => ({
  useT: () => ({
    t: (fn: (keys: { workbench: Record<string, string> }) => string) =>
      fn({ workbench: new Proxy({}, { get: (_, key) => String(key) }) }),
  }),
}));

it("requires a verified identity, drops it on edit and clears the secret after saving", async () => {
  const query = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const calls: string[] = [];
  request.mockImplementation(async (_path, options) => {
    if (!options.body) return { mode: "codex", organization: "org", available: true };
    const body = JSON.parse(options.body);
    calls.push(body.action);
    if (body.action === "probe") return { name: "Service", id: "verified-id" };
    expect(body.account).toBe("verified-id");
    return { acknowledged: true };
  });
  const view = render(
    <QueryClientProvider client={query}>
      <YunxiaoConnection wsId="ws" offline={false} />
    </QueryClientProvider>,
  );
  const input = await screen.findByLabelText("yxToken");
  const edit = (value: string) => fireEvent.change(input, { target: { value } });
  edit("temporary-input");
  fireEvent.click(screen.getByText("yxTest"));
  await screen.findByText("Service · verified-id");
  edit("other-input");
  expect(screen.queryByText("yxUse")).toBeNull();
  fireEvent.click(screen.getByText("yxTest"));
  fireEvent.click(await screen.findByText("yxUse"));
  await waitFor(() => expect(input).toHaveValue(""));
  expect(calls).toEqual(["probe", "probe", "token"]);
  expect(JSON.stringify(query.getMutationCache().getAll().map((item) => item.state))).not.toContain("other-input");
  view.unmount();
  query.clear();
});
