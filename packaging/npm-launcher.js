#!/usr/bin/env node
"use strict";
// Runs the prebuilt hostwolf binary from the matching platform package.
// No network access, no install scripts.
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

const pkg = `@hostwolf/cli-${process.platform}-${process.arch}`;
const exe = process.platform === "win32" ? "hostwolf.exe" : "hostwolf";

let bin;
try {
  bin = path.join(path.dirname(require.resolve(`${pkg}/package.json`)), "bin", exe);
} catch {
  console.error(
    `hostwolf: no prebuilt binary for ${process.platform}/${process.arch} (package ${pkg} is not installed).\n` +
      "Reinstall without --no-optional, or download a build from https://github.com/HostWolf/hostwolf-cli/releases"
  );
  process.exit(1);
}

try {
  fs.accessSync(bin, fs.constants.X_OK);
} catch {
  try { fs.chmodSync(bin, 0o755); } catch { /* read-only install: let the spawn report it */ }
}

const child = spawn(bin, process.argv.slice(2), { stdio: "inherit" });
for (const sig of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(sig, () => child.kill(sig));
child.on("error", (err) => {
  console.error(`hostwolf: could not start ${bin}: ${err.message}`);
  process.exit(1);
});
child.on("exit", (code, signal) => {
  if (signal) process.kill(process.pid, signal);
  else process.exit(code ?? 1);
});
