"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { useFeatureEnabled } from "@multica/core/config";
import { ownerPasswordOptions, saveOwnerPassword } from "@multica/core/workbench";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { useT } from "../i18n";

export function OwnerPassword({ wsId, offline }: { wsId: string; offline: boolean }) {
  const { t } = useT("auth");
  const client = useQueryClient();
  const user = useAuthStore((state) => state.user);
  const enabled = useFeatureEnabled("workbench_password_setup");
  const options = ownerPasswordOptions(wsId, user?.id ?? "");
  const { data, isError } = useQuery({ ...options, enabled: enabled && !!user && !offline, retry: false });
  const [pending, setPending] = useState(false);
  const [notice, setNotice] = useState("");
  if (!enabled || !user) return null;
  const allowed = data?.verified || data?.configured;
  const submit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!allowed || pending || offline) return;
    const form = event.currentTarget;
    const fields = new FormData(form);
    const password = String(fields.get("password") ?? "");
    const length = Array.from(password.normalize("NFC")).length;
    if (length < 15 || length > 128 || !password.trim()) return setNotice(t(($) => $.password.policy));
    if (password !== fields.get("confirm")) return setNotice(t(($) => $.password.mismatch));
    setPending(true);
    setNotice("");
    try {
      await saveOwnerPassword(password, String(fields.get("current") ?? ""));
      form.reset();
      setNotice(t(($) => $.password.saved));
    } catch {
      setNotice(t(($) => $.password.failed));
    } finally {
      await client.invalidateQueries({ queryKey: options.queryKey });
      setPending(false);
    }
  };
  return (
    <section id="login-password" className="space-y-3 px-2">
      <h2 className="text-title-sm font-semibold">{t(($) => $.password.title)}</h2>
      <p className="text-label text-muted-foreground">{user.email}</p>
      {allowed ? (
        <form className="max-w-sm space-y-3" onSubmit={submit}>
          <input type="hidden" autoComplete="username" value={user.email} />
          {data?.configured && !data.verified && (
            <div className="space-y-1">
              <Label htmlFor="owner-current">{t(($) => $.password.current)}</Label>
              <Input id="owner-current" name="current" type="password" autoComplete="current-password" required disabled={pending} />
            </div>
          )}
          <div className="space-y-1">
            <Label htmlFor="owner-password">{t(($) => $.password.next)}</Label>
            <Input id="owner-password" name="password" type="password" autoComplete="new-password" required disabled={pending} />
            <p className="text-label text-muted-foreground">{t(($) => $.password.policy)}</p>
          </div>
          <div className="space-y-1">
            <Label htmlFor="owner-confirm">{t(($) => $.password.confirm)}</Label>
            <Input id="owner-confirm" name="confirm" type="password" autoComplete="new-password" required disabled={pending} />
          </div>
          <Button type="submit" size="sm" disabled={offline || pending}>{t(($) => $.password.save)}</Button>
        </form>
      ) : data ? <p className="text-label">{t(($) => $.password.verify)}</p> : null}
      <p role="status" className="text-label">{isError ? t(($) => $.password.failed) : notice}</p>
    </section>
  );
}
