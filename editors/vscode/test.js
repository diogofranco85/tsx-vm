// Drives lspclient.js against the real `tsv lsp`: node test.js [path/to/tsv]
"use strict";
const assert = require("assert");
const os = require("os");
const path = require("path");
const { Client } = require("./lspclient");

(async () => {
  const bin = process.argv[2] || process.env.TSV_PATH || path.join(__dirname, "..", "..", "bin", "tsv");
  const published = [];
  const c = new Client(bin, ["lsp"], { onNotification: (m, p) => m === "textDocument/publishDiagnostics" && published.push(p) });
  c.start();
  const init = await c.initialize(null);
  assert.ok(init.capabilities.hoverProvider);
  const uri = "file://" + path.join(os.tmpdir(), "tsv-vscode-test.tsv");
  c.notify("textDocument/didOpen", { textDocument: { uri, version: 1, text: "let a: number = \"x\"\n" } });
  c.notify("textDocument/didChange", { textDocument: { uri, version: 2 }, contentChanges: [{ text: "let a = 1\n" }] });
  const hover = await c.request("textDocument/hover", { textDocument: { uri }, position: { line: 0, character: 4 } });
  assert.match(hover.contents.value, /let a: number/);
  assert.strictEqual(published[0].diagnostics.length, 1);
  assert.strictEqual(published[published.length - 1].diagnostics.length, 0);
  await c.stop();
  console.log("ok");
})().catch((e) => {
  console.error(e);
  process.exit(1);
});

// A server that cannot start rejects initialize and every pending request, and
// writing afterwards does not raise an uncaught EPIPE/ENOENT.
(async () => {
  let reported = null;
  const bad = new Client("/nonexistent/tsv-binary", ["lsp"], { onError: (e) => (reported = e) });
  bad.start();
  await assert.rejects(bad.initialize(null), /ENOENT/);
  await assert.rejects(bad.request("textDocument/hover", {}), /ENOENT/);
  bad.notify("textDocument/didOpen", {});
  assert.ok(reported && reported.code === "ENOENT");
  const gone = new Client(process.execPath, ["-e", "process.exit(0)"], {});
  gone.start();
  await new Promise((r) => setTimeout(r, 200));
  gone.notify("x", {});
  await assert.rejects(gone.request("y", {}));
  console.log("ok: server that cannot start");
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
