import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream, readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { parse } from "yaml";
import { channels, isNewer, validateRelease } from "./promote-release.mjs";

export async function checkAssets(dir, tag, signedMac) {
  const required = channels.filter(([, platform]) => signedMac || platform !== "mac");
  const names = readdirSync(dir).filter((name) =>
    signedMac || (!name.includes("-mac-") && !name.endsWith("-mac.yml")));
  const assets = names.map((name) => ({ name, state: "uploaded", size: statSync(join(dir, name)).size }));
  const read = (name) => readFileSync(join(dir, name), "utf8");
  const issues = await validateRelease(tag, { tag_name: tag }, assets, (asset) => read(asset.name), required);
  if (issues.length) throw new Error(issues.join("\n"));
  for (const [manifest] of required) {
    for (const file of parse(read(manifest)).files) {
      const digest = createHash("sha512");
      for await (const chunk of createReadStream(join(dir, decodeURIComponent(file.url)))) digest.update(chunk);
      if (digest.digest("base64") !== file.sha512) throw new Error("Invalid installer checksum in " + manifest);
    }
  }
  execFileSync("sha256sum", ["-c", "checksums.txt"], { cwd: dir, stdio: "inherit" });
  return names.map((name) => join(dir, name));
}

async function publish() {
  const { GITHUB_REPOSITORY: repo, GITHUB_REF_NAME: tag, SIGNED_MAC } = process.env;
  if (repo !== "nick3/multica") throw new Error("Unexpected release repository");
  const signed = SIGNED_MAC === "true";
  const files = await checkAssets("assets", tag, signed);
  const gh = (...args) => execFileSync("gh", args, { encoding: "utf8" });
  let latest;
  try {
    latest = JSON.parse(gh("api", "repos/" + repo + "/releases/latest"));
  } catch (error) {
    if (!String(error.stderr).includes("(HTTP 404)")) throw error;
  }
  if (!isNewer(tag, latest?.tag_name ?? null)) throw new Error("Use a new, higher release version");
  if (!signed && latest?.assets.some((a) => a.name === "latest-mac.yml")) {
    throw new Error("Restore macOS signing before replacing an existing macOS channel");
  }
  const notes = signed ? "Desktop and CLI builds." : "Linux and Windows desktop builds and all CLI builds. macOS installers require signing.";
  // Keep the release invisible until every asset has been uploaded.
  gh("release", "create", tag, "--verify-tag", "--draft", "--title", tag, "--notes", notes, ...files);
  gh("release", "edit", tag, "--draft=false", "--latest");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) await publish();
