import { readdir } from "node:fs/promises";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const files = [];
await collect(root);
files.sort();
for (const file of files) {
  const result = spawnSync(process.execPath, ["--check", file], { encoding: "utf8" });
  if (result.status !== 0) {
    process.stderr.write(result.stderr || result.stdout);
    process.exit(result.status || 1);
  }
}
console.log(`Syntax checked ${files.length} JavaScript modules.`);

async function collect(directory) {
  const entries = await readdir(directory, { withFileTypes: true });
  for (const entry of entries) {
    if (["data", ".git", ".test-tmp", "node_modules"].includes(entry.name)) continue;
    const location = path.join(directory, entry.name);
    if (entry.isDirectory()) await collect(location);
    else if (entry.isFile() && entry.name.endsWith(".js")) files.push(location);
  }
}
