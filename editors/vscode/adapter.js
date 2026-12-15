// The debug adapter VS Code starts: it runs `tsv debug` and wires its stdio to
// VS Code's. The DAP server is inside the tsv binary; this file only finds it.
// Plain JavaScript, no build step.
"use strict";
const { spawn } = require("child_process");

// The adapter starts before any request, so the binary is found through the
// environment (TSV_PATH) or PATH, not through launch.json.
const child = spawn(process.env.TSV_PATH || "tsv", ["debug"], { stdio: ["pipe", "pipe", "inherit"] });
child.on("error", (err) => {
  process.stderr.write(`cannot start tsv: ${err.message}. Put tsv on PATH or set TSV_PATH.\n`);
  process.exit(1);
});
child.on("exit", (code) => process.exit(code === null ? 1 : code));
process.stdin.pipe(child.stdin);
child.stdout.pipe(process.stdout);
process.stdin.on("end", () => child.stdin.end());
