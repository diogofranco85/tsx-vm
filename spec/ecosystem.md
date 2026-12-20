# Ecosystem roadmap (stage 58)

Packages outside the core, each in its own repository and with its own roadmap, built and
published like `tsv-pg` (`github.com/diogofranco85/<repo>`, `tsv publish` to
`ghcr.io/diogofranco85/<repo>`, CI on tag `v*`). They use only the public stdlib; when one
needs something the core lacks, that gap becomes a core stage and is not worked around in the
package.

Order is by how many projects need it. Each package starts with a short spec in its repo
(API, decisions, tests) before code, and a test suite that runs with `tsv test`.

| # | Repo | Scope | Depends on |
|---|---|---|---|
| E1 | `tsv-validate` | Input validation: schema builder typed from the declared type (`v.object({ ... })` infers `T`), parse to `Result<T, ValidationError[]>`, path + message per error, integration with the `tsv:http` router (`ctx.body(schema)`) | core |
| E2 | `tsv-log` | Structured logs over the core `tsv:logger`: JSON lines, child loggers with bound fields, per-request context through the fiber context, redaction of keys, transports (stdout, file with rotation) | core |
| E3 | `tsv-auth` | JWT (HS256/RS256/EdDSA, `exp`/`nbf`/`aud` checks), password hashing on core Argon2id, sessions with pluggable stores (memory, TDBC, Redis), `tsv:http` middleware and guards | E1, E5 (optional store) |
| E4 | `tsv-mail` | SMTP client over `tsv:net` with STARTTLS/TLS and AUTH PLAIN/LOGIN, MIME builder (text, HTML, attachments), pluggable transport for tests | core |
| E5 | `tsv-redis` | RESP3 client over `tsv:net` (TLS, AUTH, pipelining, pool, pub/sub on channels), the common commands typed | core |
| E6 | `tsv-jobs` | Job queue: delayed and retried jobs with backoff, concurrency limit per queue, graceful shutdown with `AbortSignal`; backends TDBC (`SKIP LOCKED` on Postgres) and Redis | E5, TDBC |

Each package's own roadmap lives in its repository (`ROADMAP.md`); this table only tracks
order and dependencies. A package is "done" here when it has a tagged release, docs in its
README and a page under `docs/ecosystem/` in this repository linking to it.
