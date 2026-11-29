import { createHash } from "node:crypto";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

export function generateServiceWorker(
  directory,
  template = readFileSync(
    new URL("./src/service-worker.js", import.meta.url),
    "utf8",
  ),
) {
  const files = ["index.html", "manifest.webmanifest"];
  for (const folder of ["assets", "icons"]) {
    files.push(
      ...readdirSync(join(directory, folder)).map(
        (name) => `${folder}/${name}`,
      ),
    );
  }
  files.sort();
  const hash = createHash("sha256").update(template);
  for (const file of files)
    hash
      .update(file)
      .update("\0")
      .update(readFileSync(join(directory, file)));
  const worker = template
    .replace("__REVISION__", JSON.stringify(hash.digest("hex").slice(0, 20)))
    .replace("__PRECACHE__", JSON.stringify(files));
  writeFileSync(join(directory, "sw.js"), worker);
}

export function pwaBuild() {
  return {
    name: "jianjia-pwa-shell",
    apply: "build",
    writeBundle(options) {
      generateServiceWorker(options.dir);
    },
  };
}
