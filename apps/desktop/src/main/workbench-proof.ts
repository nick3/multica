import { createHash, createPrivateKey, sign } from "node:crypto";
import { readFileSync } from "node:fs";
import type { OnBeforeSendHeadersListenerDetails } from "electron";
import { isTrustedRendererURL } from "./navigation-guard";

const proofHeader = "X-Workbench-Proof";

export function loadWorkbenchSigner(file: string) {
  try {
    const { origin, privateKey } = JSON.parse(readFileSync(file, "utf8"));
    const endpoint = new URL(origin);
    const key = createPrivateKey(privateKey);
    if (endpoint.protocol !== "https:" || endpoint.origin !== origin || key.asymmetricKeyType !== "ed25519") return;
    return (details: OnBeforeSendHeadersListenerDetails, renderer: string) => {
      const { requestHeaders, webContents, frame, method, uploadData } = details;
      const url = new URL(details.url);
      const headers = new Headers(requestHeaders);
      const authorization = headers.get("authorization");
      if (
        url.origin !== origin || url.search ||
        !(method === "POST" && url.pathname.startsWith("/api/workbench/") ||
          method === "PUT" && /^\/api\/issues\/[a-f0-9-]+$/.test(url.pathname)) ||
        headers.get("x-workbench-request") !== "1" || !authorization?.startsWith("Bearer ") ||
        !frame || !webContents || frame !== webContents.mainFrame ||
        !isTrustedRendererURL(frame.url, renderer) || !uploadData?.length
      ) return;
      const body = createHash("sha256");
      for (const part of uploadData) {
        if (!part.bytes) return;
        body.update(part.bytes);
      }
      const stamp = String(Date.now());
      const message = [stamp, origin, method, url.pathname,
        createHash("sha256").update(authorization).digest("hex"), body.digest("hex")].join("\n");
      requestHeaders[proofHeader] = stamp + "." + sign(null, Buffer.from(message), key).toString("base64");
    };
  } catch {
    // Pairing is optional. An absent or invalid key never enables owner writes.
    return;
  }
}
