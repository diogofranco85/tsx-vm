# Permissions (stage 26a)

Everything that touches the machine is **denied by default**. No prompt is ever shown.
The single gate is `Host.CheckPath` / `CheckEnv` / `CheckNet` / `CheckSys` (`vm/host.go`) / `CheckRun` (`vm/child.go`); remote
imports are gated at compile time by `loader.allowImport` (`compiler/module.go`).

## Kinds

| Kind | Flag | Manifest key | Scope |
|---|---|---|---|
| read / write | `--allow-read[=paths]`, `--allow-write[=paths]` | `read`, `write` | path prefixes |
| env | `--allow-env[=names]` | `env` | variable names |
| net | `--allow-net[=host[:port],...]` | `net` | `host`, `host:port`, `[v6]` |
| sys | `--allow-sys[=names]` | `sys` | `tsv:os` function names: `cpus`, `freemem`, `getPriority`, `homedir`, `hostname`, `loadavg`, `networkInterfaces`, `release`, `setPriority`, `tmpdir`, `totalmem`, `uptime`, `userInfo`, `version` (anything else is an error) |
| run | `--allow-run[=programs]` | `run` | program names (`git`) or absolute paths (`/usr/bin/git`); relative paths with a slash in the manifest are relative to it |
| import | `--allow-import[=hosts]` | `import` | remote module prefixes (`github.com`, `github.com/owner`) |
| all | `--allow-all` | `all` | everything |

A bare flag, or `true` in the manifest, grants the whole kind; a list scopes it.

HTTP transport (stage 36): `serve({ tls })` reads the certificate and key files through `CheckPath` (read); PEM given as contents needs nothing. HTTP/3 binds UDP on the listener's port through `CheckNet(listen)`; one `net` entry covers TCP and UDP. `serveStatic(root)` and each file it serves pass `CheckPath` (read); a denial is a `PermissionDenied`, not a 404. `fetch(url, { tls: { ca: { path } } })` reads the CA through `CheckPath`.

`tsv:net` TLS (stage 31): `connect` still passes `CheckNet` for the host; `tls.ca: { path }` (`Net.startTls`) and the certificate and key of `listen({ tls })` pass `CheckPath` (read); PEM given as contents needs nothing. `startTls` upgrades an already checked socket, so it adds no `net` check.

`tsv:os` (`vm/os.go`): each native that reveals the host calls `Host.CheckSys(<Node function name>)` before anything else; `platform`, `arch`, `type`, `machine`, `endianness`, `availableParallelism`, `EOL`, `devNull` and `constants` are build-time facts and need nothing. A denial is a `PermissionDenied`: `sys access to "hostname" denied; run with --allow-sys=hostname`. See `spec/decisions.md`, "tsv:os and --allow-sys".

`tsv:child_process` (`vm/child.go`): `Child.spawn` and `Child.runSync` call `Host.CheckRun(file, cwd)` before anything is created. The program checked is the one the call starts: with `shell: true`, and always for `exec`/`execSync`, that is the shell (`/bin/sh`, or the `shell` string), so granting the shell grants every program. A denial is a `PermissionDenied`: `run access to "git" denied; run with --allow-run=git`. **`--allow-run` is not a sandbox**: the child is a normal OS process that tsv permissions do not limit. See `spec/decisions.md`, "tsv:child_process and --allow-run".

`tsv:cluster` (`vm/cluster.go`): `cluster.fork()` is not gated by `--allow-run`. A worker is `tsv __cluster-worker` (the running executable, never a PATH lookup) fed by the first frame of its private IPC pipe (fd 3), which carries the primary's compiled image and its **effective** `Permissions` (including `DenyWrite`), manifest path, cwd, args and `--env-file` defaults. Nothing of that travels in argv or the environment, so neither the program nor `fork(env)` can widen it; `fork(env)` never reaches the worker's OS environment (it is the primary's, unchanged): it is an overlay seen by `process.env` (behind `--allow-env`) and by the default env of the worker's children, and programs are looked up in the process's own PATH. The channel fds are close-on-exec, live workers are capped at `max(4*CPUs, 64)`. The worker verifies the image (`vm.Verify`) before running it, and cannot fork. See `spec/decisions.md`, "tsv:cluster".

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

## Where the manifest is looked for (Security P0-A)

`tsv.package.json` and `tsv.config.json` are searched upward from the entry file's directory,
but the search stops at the first directory holding a `.git` or at `$HOME`, whichever comes
first. A file found is refused, with an error naming it and the reason (never silently
ignored), when its directory is the filesystem root or the temp directory, when it or its
directory is writable by everyone, or (Unix) when its owner is neither the current user nor
root. No file at all is not an error. A project's own manifest grants what it lists: run
untrusted projects after `tsv permissions show`/`check`.

Whatever the grants (even `all`), a program may not write `tsv.package.json`, `tsv.config.json` or
`tsv.sum` of its project (`Permissions.DenyWrite`, checked by `Host.CheckPath`; also the ones it
could create next to the entry file). `envFiles` must be relative and stay inside the manifest's
directory, also through symlinks (`tsv.package.json:line:col`). `tsv dev` keeps the permissions it
started with when a recomputation after a manifest change would grow them, and says to restart.

## Precedence

1. base `permissions`;
2. plus the profile: `--permission-profile=<name>`, else `test` for `tsv test` and
   `dev` for `tsv dev` when declared (no default profile otherwise). Profiles **add**
   (union) to the base. An unknown explicit profile is an error;
3. the command line overrides **per kind**: a flag replaces that kind's grant entirely;
   `--allow-all` grants everything. When the manifest grants `all` and a per-kind flag is given,
   the other kinds stay granted: a warning on stderr says so and `show` prints it.

`import`: with no `import` key remote imports of manifest dependencies are allowed.
A list restricts to those prefixes; `[]` denies all. A denied import is a compile
error at the import naming `--allow-import=<host>` and the manifest key.

## Denials

`PermissionDenied: <kind> access to <what> denied; run with --allow-<kind>=<what>`, followed by
` or add it to permissions.<kind> in <manifest>` when a manifest governs the run.

## Command `tsv permissions`

- `list`: profiles of the nearest manifest.
- `show [--permission-profile=x] [flags]`: effective permissions after precedence
  (`manifest`, `profile`, `read`, `write`, `env`, `net`, `sys`, `run`, `import`).
- `describe`: explains each kind and flag.
- `check [flags] <file.tsv>`: compiles and lists the gated natives linked into the program
  (`vm.NativePermission`) per kind with `granted` / `not granted`; exit 1 if any is missing.
  It is an upper bound (linked, not necessarily called).
