// A tiny Language Server Protocol client over a child process's stdio: JSON-RPC
// 2.0 with Content-Length framing. It knows nothing about VS Code, so it can be
// tested with plain node (test.js). No npm dependency.
"use strict";
const { spawn } = require("child_process");

class Client {
  // command and args start the server; onNotification(method, params) receives
  // what the server sends (publishDiagnostics...); onExit(code) when it ends.
  constructor(command, args, { onNotification, onExit, onError } = {}) {
    this.command = command;
    this.args = args;
    this.onNotification = onNotification || (() => {});
    this.onExit = onExit || (() => {});
    this.onError = onError || (() => {});
    this.nextId = 1;
    this.pending = new Map();
    this.buffer = Buffer.alloc(0);
    this.proc = null;
  }

  start(cwd) {
    this.proc = spawn(this.command, this.args, { cwd, stdio: ["pipe", "pipe", "inherit"] });
    this.proc.on("error", (err) => {
      // The binary could not start (ENOENT...): nothing will ever answer.
      this.failPending(err);
      this.onError(err);
    });
    // Writing to a server that is gone raises EPIPE on stdin: not an uncaught error.
    this.proc.stdin.on("error", () => {});
    this.proc.on("exit", (code) => {
      this.failPending(new Error("the server exited"));
      this.onExit(code);
    });
    this.proc.stdout.on("data", (chunk) => {
      this.buffer = Buffer.concat([this.buffer, chunk]);
      this.drain();
    });
  }

  failPending(err) {
    this.dead = err;
    for (const { reject } of this.pending.values()) reject(err);
    this.pending.clear();
  }

  drain() {
    for (;;) {
      const sep = this.buffer.indexOf("\r\n\r\n");
      if (sep < 0) return;
      const m = /Content-Length:\s*(\d+)/i.exec(this.buffer.slice(0, sep).toString("ascii"));
      if (!m) {
        // A header without a length cannot be framed: drop it and go on.
        this.buffer = this.buffer.slice(sep + 4);
        continue;
      }
      const start = sep + 4;
      const end = start + Number(m[1]);
      if (this.buffer.length < end) return;
      const body = this.buffer.slice(start, end).toString("utf8");
      this.buffer = this.buffer.slice(end);
      let msg;
      try {
        msg = JSON.parse(body);
      } catch (e) {
        continue;
      }
      this.handle(msg);
    }
  }

  handle(msg) {
    if (msg.method !== undefined && msg.id === undefined) {
      this.onNotification(msg.method, msg.params);
    } else if (msg.method !== undefined) {
      // A request from the server (none are expected): answer that it is unsupported.
      this.write({ jsonrpc: "2.0", id: msg.id, error: { code: -32601, message: "not supported" } });
    } else if (this.pending.has(msg.id)) {
      const { resolve, reject } = this.pending.get(msg.id);
      this.pending.delete(msg.id);
      if (msg.error) reject(new Error(msg.error.message));
      else resolve(msg.result);
    }
  }

  write(msg) {
    if (!this.proc || this.dead || !this.proc.stdin.writable) return;
    const data = Buffer.from(JSON.stringify(msg), "utf8");
    this.proc.stdin.write(`Content-Length: ${data.length}\r\n\r\n`);
    this.proc.stdin.write(data);
  }

  request(method, params) {
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      if (this.dead) return reject(this.dead);
      this.pending.set(id, { resolve, reject });
      this.write({ jsonrpc: "2.0", id, method, params });
    });
  }

  notify(method, params) {
    this.write({ jsonrpc: "2.0", method, params });
  }

  async initialize(rootUri) {
    const result = await this.request("initialize", { processId: process.pid, rootUri, capabilities: {} });
    this.notify("initialized", {});
    return result;
  }

  async stop() {
    try {
      await this.request("shutdown", null);
      this.notify("exit", null);
    } catch (e) {
      // the server is already gone
    }
    if (this.proc) this.proc.stdin.end();
  }
}

module.exports = { Client };
