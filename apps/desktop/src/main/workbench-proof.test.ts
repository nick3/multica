// @vitest-environment node
import { createHash, generateKeyPairSync, verify } from "node:crypto";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { OnBeforeSendHeadersListenerDetails } from "electron";
import { expect, it } from "vitest";
import { loadWorkbenchSigner } from "./workbench-proof";

it("signs only owner writes from the main renderer to the paired server", () => {
  const dir = mkdtempSync(join(tmpdir(), "workbench-test-"));
  const file = join(dir, "device.json");
  const origin = "https://example.test";
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  expect(loadWorkbenchSigner(file)).toBeUndefined();
  writeFileSync(file, JSON.stringify({ origin, privateKey: privateKey.export({ format: "pem", type: "pkcs8" }) }));
  const sign = loadWorkbenchSigner(file);
  rmSync(dir, { recursive: true });
  const renderer = "file:///app/index.html";
  const frame = { url: renderer + "#/workbench" };
  const body = Buffer.from(JSON.stringify({ revision: 42 }));
  const path = "/api/workbench/acknowledge";
  const headers = { Authorization: "Bearer fixture", "X-Workbench-Request": "1" };
  function proof(overrides: object) {
    const requestHeaders: Record<string, string> = { ...headers };
    sign?.({
      frame, webContents: { mainFrame: frame }, method: "POST", url: origin + path,
      requestHeaders, uploadData: [{ bytes: body }], ...overrides,
    } as unknown as OnBeforeSendHeadersListenerDetails, renderer);
    return requestHeaders["X-Workbench-Proof"];
  }
  expect(proof({ url: "https://other.test" + path })).toBeUndefined();
  expect(proof({ frame: { url: renderer } })).toBeUndefined();
  expect(proof({ url: origin + "/api/users" })).toBeUndefined();
  expect(proof({ uploadData: [{ file: "other" }] })).toBeUndefined();
  expect(proof({ method: "PUT", url: origin + "/api/issues/abcd-1234" })).toBeTruthy();
  const [stamp, signature] = proof({}).split(".");
  const digest = (value: string | Buffer) => createHash("sha256").update(value).digest("hex");
  const text = [stamp, origin, "POST", path, digest(headers.Authorization), digest(body)].join("\n");
  expect(verify(null, Buffer.from(text), publicKey, Buffer.from(signature, "base64"))).toBe(true);
});
