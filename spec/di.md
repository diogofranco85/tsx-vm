# Dependency injection (stage 19)

The container is the standard module `"di"` (`stdlib/modules/di.tsv`,
written in TSX-VM): `import { injectable, container } from "tsv:di"`. No other
standard module depends on it. There is no AppModule and there are no service
providers: only a class marked `@injectable`, `@singleton` or `@scoped` is
resolvable, as in tsyringer.

## Tokens

A token says what is asked for: a **class**, an **interface** or a **string**.
Every provider is stored under a key: `c:<type index>` for a class, `i:<type
index>` for an interface, `n:<name>` for a name.

An interface has no run-time value in TypeScript; here the compiler knows
it. Where a call of the container (`register`, `resolve`, `resolveAll`,
`isRegistered`, `override`, `swap`, `when`, `needs`, `provide`) or of `@inject`
and `@injectAll` takes a bare class or interface name, the checker rewrites it
into a `Token<T>` built by `classToken`/`ifaceToken`, from the type table
index of that type. So `container.resolve(Logger)` returns `Logger`.
`Token<T>` is the one type of `di`, and `T` is what a resolution gives back.
Nothing is generated per interface; the compiler only writes the index.

A class given where its interface is expected (`useClass: FileLogger` for a
`Logger`) becomes a token that reads the class's own entry (`classTokenAs`):
an entry can only be read as the type it was stored with, so a value of one
type never becomes another's by a cast.

## Which class a parameter gets

For each constructor parameter of an injectable class, in this order:

1. `@inject(token)`: a class, an interface or a string literal. It is also
   contextual binding: `@inject(FileLogger) logger: Logger`.
2. `@injectAll(Interface)` on a `Interface[]`: every implementation, in
   declaration order.
3. `EventEmitter<E>` (from `tsv:events`): the container's own emitter of `E`,
   `container.events<E>()`, the one its `@OnEvent<E>` handlers are subscribed
   to. Nothing registers it; a child container gives its parent's unless
   `useEvents` replaced it. In the providers table it is a dependency by name,
   `$events` (no bytecode change).
4. A class type: that class, which must be injectable.
5. An interface type: its implementation. An interface is implemented by a
   class that names it in `implements`, or in the `implements` option of its
   decorator (`@injectable({ implements: Logger })`). **Exactly one**
   implementation resolves without `@inject`; none is an error; several are an
   error asking for `@inject(Class)` or `@inject("name")`.
6. Anything else (`number`, `string`...) needs `@inject("name")`.

A parameter typed `T | null` is optional: it is null when nothing provides
`T`.

## Decorators and options

| Decorator | Effect |
|---|---|
| `@injectable(options?)` | resolvable, transient by default |
| `@singleton(options?)` | one instance for the container |
| `@scoped("name", options?)` | one instance per active scope called `name` |
| `@inject(token)` | the token of a constructor parameter |
| `@injectAll(Interface)` | all implementations |
| `@registry([provide(...)])` | declarative registrations, applied where the class is declared |

Options (an object literal, with literal values, so the compiler reads them):
`lifecycle` (`"transient" | "singleton" | "scoped"`), `scope` (for `scoped`),
`implements` (an interface or a list), `name`, `tags`, `eager` and `lazy`
(`lazy: false` is `eager: true`). An eager singleton is built by
`container.start()`. A scoped class cannot be eager, and `@singleton` and
`@scoped` already fix the lifecycle. `@autoInjectable` is not provided: it
would rewrite the constructor, and a decorator can only attach metadata
(spec/types.md, "Decorators").

## The container

```
register(token, provider, options?)   registerSingleton   registerInstance
resolve<T>(token)   resolveAll   resolveAsync   isRegistered
createChildContainer()   clearInstances()   dispose()   start()
call(handler)   override(token, provider)   swap(token, provider) -> undo
when(Consumer).needs(Token).give(provider)
scope(name, fn)   scopeOf(name, fn)
```

A provider is `{ useValue | useFactory | useAsync | useClass | useToken }`, with
optional `init` and `destroy`. A factory receives a `Resolver`
(`get`, `getOrNull`, `all`). `register` takes `{ lifecycle, scope, name, tags,
eager }`. The last registration of a token wins; a child container sees its
parent's registrations, and what it registers for a token hides the parent's
for that token. `resolve` never returns `any`: it returns the `T` of its token.

Contextual binding is `container.when(Consumer).needs(Logger).give(...)`. The
decorator form is `@inject(Class)` on the parameter.

## Lifecycles and scopes

- **transient**: a new instance at each resolution.
- **singleton**: cached in the container that registered it.
- **scoped**: cached in the active scope of the running fiber. A scope is made
  by `container.scope("request", async () => { ... })`, which disposes it
  afterwards; resolving a scoped class with no active scope of that name is an
  error.

The scope lives in the **fiber context** (spec/concurrency.md, section 11), so
a function called from the scope, and every fiber and timer it creates, sees
it; two requests running at once never share one.

Nested scopes form a chain: `"tx"` inside `"req"` leaves `"req"` reachable, and
a scoped class is looked up by name along it. A transient made while a scope
is active is destroyed (`onDestroy`) with that scope, not kept until `dispose`.

A singleton is created, tracked and disposed by the container that **owns its
registration**, and its dependencies are resolved through that owner: a child
container's `dispose` never destroys the parent's singleton, and a child's
overrides are never captured in it. Concurrent `resolveAsync` calls await one
build (one `onInit`, one `onDestroy`); a failed `onInit` is not cached.

## Registration order

The registration of every statically known provider of a module (the classes
marked `@injectable`, `@singleton`, `@scoped`, and their interface bindings)
runs **before** the module's top-level code, like a function declaration, so a
class may be resolved above its declaration. Decorators still run where the
class is declared (spec/types.md, "Decorators"). `@registry` and calls to
`container.register` run in place, as ordinary code.

An explicit `register(Interface, ...)` replaces the implementations found
through `implements` for single resolution (the last registration wins);
`resolveAll` still lists everything. A provider registered under a class token
must give that class: `register<Animal>(Dog, ...)` is a compile error.

## Limits

- A singleton that depends, even through transients, on a `@scoped` class is a
  compile error (it would keep the first scope's instance).
- A scope is found through the fiber context; code outside it, with no
  scope of that name active, fails with a `DiError`.

## Async providers and hooks

`useAsync: async (r) => ...` and an `onInit(): void | Promise<void>` method are
**awaited** by `resolveAsync(token)` and by `start()`. `resolve` on such a
provider is an error telling you to use `resolveAsync`, as is a transient
provider needing them as a dependency (ponytail). `onDestroy()` is called by
`container.dispose()` (and by the end of a scope for a scoped instance), **in
reverse creation order**, awaiting each; one that throws does not stop the
rest, and the errors are reported together.

## Graph validation

At compile time, for every injectable class, the compiler checks each
dependency and reports the **chain** that reaches it, with file:line:col of the
parameter:

```
app.tsv:12:44: UserController -> UserService -> Logger: no implementation registered for interface Logger
app.tsv:5:44: S -> Logger: several implementations of Logger (F, C): use @inject(Class) or @inject("name")
app.tsv:5:44: A -> B -> C -> A: circular dependency
app.tsv:4:44: A -> Plain: Plain is not injectable: mark it @injectable, @singleton or @scoped, ...
```

It also rejects: two of `@injectable`/`@singleton`/`@scoped` on a class, an
abstract class, a scoped class without a scope or marked eager, an option that
is not a literal, `@inject` or `@injectAll` on a class that is not injectable,
an `@injectAll` parameter that is not `Interface[]`, and a primitive parameter
without `@inject("name")`.

What it cannot see: a provider registered at run time through the API
(`container.register(Logger, ...)`). A type that the program registers that
way is left out of the check (a dependency on it is not an error), and
`resolve` throws a `DiError` with the same chain format instead:

```
DiError: Top -> Svc -> "DB": no provider registered for "DB"
DiError: "CYC" -> "CYC": circular dependency
```

## Bytecode

Version 7 adds the **providers table**: an optional `Provider` after each
class metadata entry (spec/bytecode.md, "Providers table").

## Configuration

`config.string/required/int/bool` and `fromEnv.string/int/bool` read the
environment through `process.env` (stage 16a), so they need `--allow-env`:
`container.register<number>("PORT", fromEnv.int("PORT", 8080))`.

## Differences from tsyringer and Nest

- Interfaces are tokens (tsyringer needs a string or a symbol, Nest an
  abstract class or `@Inject("TOKEN")`).
- The graph is checked at compile time; tsyringer and Nest find out when they
  resolve or boot.
- No `@autoInjectable`, no property or method injection decorators (use
  `container.call`), no module system, no `forwardRef` (a cycle is an error),
  no request-scoped providers that infect their dependents implicitly: the
  scope is explicit.
