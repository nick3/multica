import { strict as assert } from "node:assert";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { parse, stringify } from "yaml";
import { checkAssets } from "./fork-release.mjs";
import { channels } from "./promote-release.mjs";

test("only main publishes branch images and stable releases require tag verification", () => {
  const load = (name) => parse(readFileSync(new URL("../.github/workflows/" + name + ".yml", import.meta.url), "utf8"));
  const build = load("fork-build");
  assert.deepEqual(build.on.push.branches, ["**"]);
  assert.equal(build.permissions.contents, "read");
  assert.equal(build.jobs.ghcr.needs, "images");
  assert.equal(build.jobs.ghcr.if, "github.repository == 'nick3/multica' && github.event_name == 'push' && github.ref == 'refs/heads/main' && !github.event.deleted");
  assert.deepEqual(build.jobs.ghcr.permissions, { packages: "write" });
  assert.equal(build.jobs["verify-ghcr"].needs, "ghcr");
  assert.deepEqual(build.jobs["verify-ghcr"].permissions, { packages: "read" });
  assert.match(build.jobs.publish.if, /inputs.stable/);
  assert.equal(load("release").jobs.fork.needs, "verify");
  const config = parse(readFileSync(new URL("../apps/desktop/electron-builder.yml", import.meta.url), "utf8"));
  assert.equal(config.publish.owner + "/" + config.publish.repo, "nick3/multica");
});

test("only signed macOS builds enter the feed and mismatched updates fail closed", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "fork-assets-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const write = (name, data) => writeFileSync(join(dir, name), data);
  const hash = (algorithm, format) => createHash(algorithm).update("file").digest(format);
  let checksums = "";
  for (const os of ["darwin", "linux", "windows"]) {
    for (const arch of ["amd64", "arm64"]) {
      const ext = os === "windows" ? "zip" : "tar.gz";
      for (const name of [`multica_${os}_${arch}.${ext}`, `multica-cli-1.2.3-${os}-${arch}.${ext}`]) {
        write(name, "file");
        checksums += hash("sha256", "hex") + "  " + name + "\n";
      }
    }
  }
  write("checksums.txt", checksums);
  for (const [manifest, platform, arch, ext] of channels) {
    const url = `multica-desktop-1.2.3-${platform}-${arch}.${ext}`;
    write(url, "file");
    write(manifest, stringify({version:"1.2.3", files:[{url, size:4, sha512:hash("sha512","base64")}]}));
  }
  const released = await checkAssets(dir, "v1.2.3", false);
  assert.equal(released.some((path) => path.endsWith("-mac.yml")), false);
  assert.equal((await checkAssets(dir, "v1.2.3", true)).length, released.length + 4);
  write("multica-desktop-1.2.3-windows-x64.exe", "oops");
  await assert.rejects(checkAssets(dir, "v1.2.3", false), /checksum/);
});
