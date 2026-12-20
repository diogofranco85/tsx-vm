// Expands every snippet with its placeholder defaults and compiles the result with `tsv build`.
// Usage: node editors/vscode/snippets.test.js [path/to/tsv]
const fs = require("fs"), os = require("os"), path = require("path"), cp = require("child_process");
const tsv = process.argv[2] || path.join(__dirname, "..", "..", "bin", "tsv");
const raw = fs.readFileSync(path.join(__dirname, "snippets", "tsv.code-snippets"), "utf8");
const snippets = JSON.parse(raw.replace(/^\s*\/\/.*$/gm, ""));

// Expands LSP/VS Code snippet syntax: ${n:default} (nested), $n, ${n}, \$ \} \\.
function expand(s) {
  let i = 0;
  function seq(stop) {
    let out = "";
    while (i < s.length) {
      const c = s[i];
      if (c === "\\" && i + 1 < s.length) { out += s[i + 1]; i += 2; }
      else if (stop && c === "}") { return out; }
      else if (c === "$" && s[i + 1] === "{") {
        i += 2;
        while (/\d/.test(s[i])) i++;
        if (s[i] === ":") { i++; out += seq(true); }
        i++; // the closing }
      } else if (c === "$" && /\d/.test(s[i + 1])) { i += 2; }
      else { out += c; i++; }
    }
    return out;
  }
  return seq(false);
}

const prelude = `
import { test, describe, expect } from "tsv:test"
import { testClient } from "tsv:test/http"
import { http } from "tsv:http"
import { injectable, singleton, container } from "tsv:di"
import { OnEvent, EventEmitter } from "tsv:events"
import { taskGroup, withTimeout, boundedChannel, select, after, sleep, Mutex, Disposable } from "tsv:flow"
import { TDBC } from "tsv:tdbc"
`;
const decls = `
trait Show { label(): string }
class Base { constructor(x: number) {} }
const value: number = 1
const items: number[] = [1, 2]
const pair: [number, number] = [1, 2]
const obj = { a: 1, b: 2 }
const p = new Point(1, 2)
const n = 1
const app = http.create()
const db = await TDBC.connect("sqlite::memory:")
const ch = boundedChannel<string>(1)
function work(): Promise<number> { return Promise.resolve(1) }
function double(x: number): number { return x * 2 }
function parse(s: string): Result<number, string> { return Ok(1) }
class Res { dispose(): void {} }
class ARes { async asyncDispose(): Promise<void> {} }
class Tag {}
class Vec {}
record Point(x: number, y: number)
interface Events { "join": (name: string) => void }
@injectable()
class Dep {}
interface Row { id: number }
class Service {}
`;
// Contexts a snippet may live in: top level, functions, a task group, a match, a class body.
const wraps = [
  (b) => b,
  (b) => `function f(): void {\n${b}\n}`,
  (b) => `async function f(): Promise<void> {\n${b}\n}`,
  (b) => `function f(): Result<number, string> {\n${b}\nreturn Ok(1)\n}`,
  (b) => `async function f(): Promise<void> {\nawait taskGroup(async (g) => {\n${b}\n})\n}`,
  (b) => `function f(): string {\nreturn match (value) {\n${b}\ndefault: "other"\n}\n}`,
  (b) => `class C {\n${b}\n}`,
];
// Environments: the prelude and fixtures, the prelude alone, nothing (the snippet declares its own).
const envs = [(imp, b) => prelude + imp + "\n" + decls + "\n" + b, (imp, b) => prelude + imp + "\n" + b, (imp, b) => imp + "\n" + b];

function compile(src, dir) {
  const f = path.join(dir, "t.tsv");
  fs.writeFileSync(f, src);
  const r = cp.spawnSync(tsv, ["build", "--no-cache", "-o", path.join(dir, "t.tsvc"), f], { encoding: "utf8" });
  return r.status === 0 ? null : (r.stderr || r.stdout).trim().split("\n")[0];
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), "tsv-snip-"));
fs.writeFileSync(path.join(dir, "module.tsv"), "export const name: number = 1\n");
let fail = 0;
const prefixes = new Set();
for (const [name, sn] of Object.entries(snippets)) {
  if (prefixes.has(sn.prefix)) { console.log(`FAIL ${name}: duplicate prefix ${sn.prefix}`); fail++; }
  prefixes.add(sn.prefix);
  const body = expand((Array.isArray(sn.body) ? sn.body : [sn.body]).join("\n"));
  const lines = body.split("\n");
  const imports = lines.filter((l) => l.startsWith("import ")).join("\n");
  const rest = lines.filter((l) => !l.startsWith("import ")).join("\n");
  let err = "no wrapper";
  for (const env of envs) for (const w of wraps) {
    const e = compile(env(imports, w(rest)), dir);
    if (!e) { err = null; break; }
    if (err === "no wrapper") err = e;
  }
  if (err === null) { /* ok */ }
  if (err) { console.log(`FAIL ${name} (${sn.prefix}): ${err}`); fail++; }
}
fs.rmSync(dir, { recursive: true, force: true });
console.log(`${Object.keys(snippets).length} snippets, ${fail} failed`);
process.exit(fail ? 1 : 0);
