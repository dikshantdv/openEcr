// Writes THIRD_PARTY_NOTICES: the license and notice files of every Go module compiled into the
// binary and every npm package that can end up in the web UI. Run with `make notices`.
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const root = new URL("..", import.meta.url).pathname;
const LEGAL = /^(licen[sc]e|copying|notice|patents)/i;

function legalText(dir) {
  return readdirSync(dir, { withFileTypes: true })
    .filter((e) => e.isFile() && LEGAL.test(e.name) && !/\.(go|js|ts)$/.test(e.name))
    .map((e) => e.name)
    .sort()
    .map((name) => readFileSync(join(dir, name), "utf8").replace(/\r\n/g, "\n").trim())
    .join("\n\n");
}

const packages = [];

const format = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}";
const mods = execFileSync("go", ["list", "-deps", "-f", format, "./cmd/openecr"], {
  cwd: root,
  encoding: "utf8",
  env: { ...process.env, GOOS: "linux", GOARCH: "amd64", CGO_ENABLED: "0" },
});
for (const line of [...new Set(mods.split("\n").filter(Boolean))].sort()) {
  const [name, version, dir] = line.split("\t");
  packages.push({ name, version, text: legalText(dir) });
}
const goroot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
// Homebrew keeps the Go license one level above GOROOT.
const goDir = [goroot, join(goroot, "..")].find((d) => existsSync(join(d, "LICENSE")));
packages.push({ name: "Go standard library and runtime", version: "", text: goDir ? legalText(goDir) : "" });

const lock = JSON.parse(readFileSync(join(root, "web/package-lock.json"), "utf8")).packages;
for (const [path, info] of Object.entries(lock).sort(([a], [b]) => (a < b ? -1 : 1))) {
  if (!path || info.dev) continue;
  const name = path.replace(/^.*node_modules\//, "");
  const text = legalText(join(root, "web", path));
  packages.push({ name, version: info.version, text: text || `License: ${info.license} (the package has no license file)` });
}

const missing = packages.filter((p) => !p.text).map((p) => p.name);
if (missing.length) throw new Error(`no license file found for: ${missing.join(", ")}`);

const line = "=".repeat(80);
writeFileSync(
  join(root, "THIRD_PARTY_NOTICES"),
  `openEcr includes the following third-party software.\n\n` +
    packages.map((p) => `${line}\n${`${p.name} ${p.version}`.trim()}\n${line}\n\n${p.text}\n`).join("\n"),
);
console.log(`THIRD_PARTY_NOTICES: ${packages.length} packages`);
