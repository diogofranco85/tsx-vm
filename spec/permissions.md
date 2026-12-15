# Permissions (stage 26a)

Everything that touches the machine is **denied by default**. No prompt is ever shown.
The single gate is `Host.CheckPath` / `CheckEnv` / `CheckNet` (`vm/host.go`); remote
imports are gated at compile time by `loader.allowImport` (`compiler/module.go`).

## Kinds

| Kind | Flag | Manifest key | Scope |
|---|---|---|---|
| read / write | `--allow-read[=paths]`, `--allow-write[=paths]` | `read`, `write` | path prefixes |
| env | `--allow-env[=names]` | `env` | variable names |
| net | `--allow-net[=host[:port],...]` | `net` | `host`, `host:port`, `[v6]` |
| import | `--allow-import[=hosts]` | `import` | remote module prefixes (`github.com`, `github.com/owner`) |
| all | `--allow-all` | `all` | everything |

A bare flag, or `true` in the manifest, grants the whole kind; a list scopes it.

HTTP transport (stage 36): `serve({ tls })` reads the certificate and key files through `CheckPath` (read); PEM given as contents needs nothing. HTTP/3 binds UDP on the listener's port through `CheckNet(listen)`; one `net` entry covers TCP and UDP. `serveStatic(root)` and each file it serves pass `CheckPath` (read); a denial is a `PermissionDenied`, not a 404. `fetch(url, { tls: { ca: { path } } })` reads the CA through `CheckPath`.

## Manifest

In `tsv.package.json`, under `"tsv"`:

```json
{ "tsv": { "permissions": {
    "read": ["./data"], "env": ["PORT"], "net": true, "import": ["github.com"],
    "profiles": { "dev": { "write": ["./out"] }, "test": { "env": true } }
} } }
```

Relative `read`/`write` scopes resolve against the manifest's directory. Unknown keys,
wrong types and malformed `net` scopes are diagnostics `tsv.package.json:line:col`.

## Precedence

1. base `permissions`;
2. plus the profile: `--permission-profile=<name>`, else `test` for `tsv test` and
   `dev` for `tsv dev` when declared (no default profile otherwise). Profiles **add**
   (union) to the base. An unknown explicit profile is an error;
3. the command line overrides **per kind**: a flag replaces that kind's grant entirely;
   `--allow-all` grants everything.

`import`: with no `import` key remote imports of manifest dependencies are allowed.
A list restricts to those prefixes; `[]` denies all. A denied import is a compile
error at the import naming `--allow-import=<host>` and the manifest key.

## Denials

`PermissionDenied: <kind> access to <what> denied; run with --allow-<kind>=<what>`, followed by
` or add it to permissions.<kind> in <manifest>` when a manifest governs the run.

## Command `tsv permissions`

- `list`: profiles of the nearest manifest.
- `show [--permission-profile=x] [flags]`: effective permissions after precedence
  (`manifest`, `profile`, `read`, `write`, `env`, `net`, `import`).
- `describe`: explains each kind and flag.
- `check [flags] <file.tsv>`: compiles and lists the gated natives linked into the program
  (`vm.NativePermission`) per kind with `granted` / `not granted`; exit 1 if any is missing.
  It is an upper bound (linked, not necessarily called).
