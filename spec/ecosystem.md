# Ecosystem roadmap (stage 58)

Packages outside the core, each in its own repository and with its own roadmap, built and
published like `tsv-pg` (`github.com/diogofranco85/<repo>`, `tsv publish` to
`ghcr.io/diogofranco85/<repo>`, CI on tag `v*`). They use only the public stdlib; when one
needs something the core lacks, that gap becomes a core stage and is not worked around in the
package.

DDD and SOLID are mandatory for every ecosystem package. Its spec must name the bounded context,
its vocabulary and invariants. Keep application policies independent of I/O; use narrow ports at
real substitution boundaries, and test the policies separately from their infrastructure adapters.
Document public APIs with `/** ... */` JSDoc in the source. Verify that `tsv build --lib` preserves
usage constraints and options in the generated `.d.tsv` so consumers can read them in the editor.

Order is by how many projects need it. Each package starts with a short spec in its repo
(API, decisions, tests) before code, and a test suite that runs with `tsv test`.

| # | Repo | Scope | Depends on |
|---|---|---|---|
| E1 | `tsv-validate` | Validation and transformation in the style of class-validator + class-transformer, on classes and records (design below) | core stage for record decorators |
| E2 | `tsv-log` | Structured logs over the core `tsv:logger`: JSON lines, child loggers with bound fields, per-request context through the fiber context, redaction of keys, transports (stdout, file with rotation) | core |
| E3 | `tsv-auth` | JWT (HS256/RS256/EdDSA, `exp`/`nbf`/`aud` checks), password hashing on core Argon2id, sessions with pluggable stores (memory, TDBC, Redis), `tsv:http` middleware and guards | E1, E5 (optional store) |
| E4 | `tsv-mail` | SMTP client over `tsv:net` with STARTTLS/TLS and AUTH PLAIN/LOGIN, MIME builder (text, HTML, attachments), pluggable transport for tests | core |
| E5 | `tsv-redis` | RESP3 client over `tsv:net` (TLS, AUTH, pipelining, pool, pub/sub on channels), the common commands typed | core |
| E6 | `tsv-jobs` | Job queue: delayed and retried jobs with backoff, concurrency limit per queue, graceful shutdown with `AbortSignal`; backends TDBC (`SKIP LOCKED` on Postgres) and Redis | E5, TDBC |

Core `tsv:crypto` provides `signJwtData` and `verifyJwtData` for RS256 and Ed25519 EdDSA. Token serialization and claim validation remain package responsibilities.

Each package's own roadmap lives in its repository (`ROADMAP.md`); this table only tracks
order and dependencies. A package is "done" here when it has a tagged release, docs in its
README and a page under `docs/ecosystem/` in this repository linking to it.

## E1 `tsv-validate` design (owner decision 2026-12-20)

Style of **class-validator + class-transformer**: rules are field decorators on the declared
type; there is no schema builder (the language has no mapped/conditional types, so a schema
cannot infer its type). It must work the same on `class` and on `record`.

```ts
import { IsEmail, MinLength, Min, IsOptional, ValidateNested, Type, Expose, Exclude, Transform,
         plainToInstance, instanceToPlain, validate } from "diogofranco85/tsv-validate"

record Endereco(@MinLength(3) rua: string, @Matches(/^\d{5}-\d{3}$/) cep: string)

class CriarUsuario {
  @MinLength(2) nome: string
  @IsEmail() @Transform((s: string) => s.toLowerCase()) email: string
  @Min(18) idade: number
  @IsOptional() bio: string | null
  @ValidateNested() @Type(Endereco) endereco: Endereco
  @Exclude() senhaHash: string
}

const u = plainToInstance<CriarUsuario>(jsonValue)   // Result<CriarUsuario, ValidationError[]> (shape + types)
const errs = validate(obj)                            // ValidationError[]: { path, constraint, message }
const plain = instanceToPlain(obj)                    // honours @Expose/@Exclude/@Transform
```

- class-validator names: `IsString`, `IsNumber`, `IsInt`, `IsBoolean`, `IsEmail`, `IsUrl`,
  `IsUUID`, `IsDate`, `IsEnum`, `IsIn`, `Min`, `Max`, `MinLength`, `MaxLength`, `Length`,
  `Matches`, `ArrayMinSize`, `ArrayMaxSize`, `IsOptional`, `ValidateNested`, `ValidateIf`,
  groups, custom constraints (`registerConstraint`), messages per locale (pt-BR, en).
- class-transformer names: `plainToInstance`, `instanceToPlain`, `@Expose`, `@Exclude`,
  `@Type`, `@Transform`; `excludeExtraneousValues` option.
- `tsv:http` integration: `body<T>()` middleware, 422 with `{ errors: [{ path, message }] }`.
- Records: `plainToInstance` builds a record through its constructor and `validate` reads its
  components like class fields; `new` and `copy(...)` do not validate by themselves.

Core prerequisites (each a small core stage, measured before the package starts):
1. Decorators on record components (`parser_record.go` refuses them today), registered as
   field decorators of the generated class.
2. Reading and constructing instances by field name at runtime for the decorated class
   (what `JSON.parse<R>` already does internally), exposed through `tsv:decorators`
   metadata so the package needs no compiler intrinsic.
