# Agent Instructions

## Build Commands

```bash
go mod download && go mod verify   # dependencies
make build                         # ./bin/mangathr (CGO disabled, static)
make test                          # go vet + go test -race ./...
make cross-build VERSION=v3.0.0    # dist/<os>-<arch>/ for darwin/linux × arm64/amd64
make clean
```

The module's minimum is **Go 1.26** (the patched `golang.org/x` packages need it); the Dockerfile and CI build with **Go 1.27**. Keep both on Go versions that still get security fixes. When adding dependencies, prefer versions whose `go.mod` declares ≤ 1.26, or `go get` will raise the module's Go version.

Docker: `docker/build/Dockerfile` has one Go build stage and two image targets: `mini` (distroless, default/last stage) and `jxl` (alpine + libjxl-tools). `.github/workflows/docker-publish.yml` builds both as a matrix, after `test.yml` (`make test`, also run on every branch push and PR) passes. `latest`/`mini`/`jxl` move only on release tags; branches publish `<branch>[-variant]`, and every build also gets `sha-<short>[-variant]`. A new variant means a new stage plus a matrix entry, and the README tag table.

Version info is injected with `-ldflags "-X main.version=… -X main.commit=…"` (`make build VERSION=… COMMIT=…`). `.dockerignore` keeps `.git` out of the Docker build, so the workflow passes both as build args. Locally, add `--build-arg COMMIT=$(git rev-parse --short HEAD)` or the image's version has no commit. `go install` builds have no ldflags, so `main` takes their version from the build info (which has no commit).

## Regenerating code

- **ent** (DB schema in `ent/schema/`): `go generate ./ent/...`
- **MangaPlus protobuf**: `protoc --go_out=. --go_opt=paths=source_relative internal/source/mangaplus/proto/mangaplus.proto`. Don't hand-edit `mangaplus.pb.go`; its raw descriptor embeds the Go package path.

## Architecture

```
cmd/mangathr/       Cobra commands, one file per area. Thin: flags → prompts (ui) → core → render.
internal/
  core/             All behaviour: Download, Track, Untrack, Tracked, Update, Sync, Convert (backlog). App holds config,
                    source instances, downloader, hook dispatcher and a lazily opened store.
  config/           Load(path, sets, environ): YAML (${VAR} expanded, except exec hook args/env) → env (MANGATHR_*)
                    → --set, on one yaml.Node tree. Env vars that don't name a real key path are skipped (k8s service
                    links); lists can't be set. Values that came from ${VAR} are masked by Redacted.
                    Decode() matches keys case-insensitively and rejects unknown keys.
  source/           Source/Trackable/Connection interfaces, registry, shared chapter helpers
                    (FilterGroups, Unseen, Select, SortKey, Label).
    mangadex/ cubari/ mangaplus/ kmanga/   implementations; all/ blank-imports them.
  download/         Downloader: pages → (convert) → .part cbz/dir → rename. Filename templates (Name, Clean).
  convert/          Runs pages through the user's own encoder (download.convert); size Stats. No encoders shipped.
  metadata/         Agent registry: comicinfo, json.
  hook/             Dispatcher (event filter, aggregate, fireIfEmpty, abortOnError) + types: discord, webhook, exec.
  store/            Thin ent wrapper: Open (migrate), Lock, List, Find, SeenIDs, SeenCounts, Track, MarkSeen, Untrack.
                    List/Find don't load chapters; update reads SeenIDs per manga.
  httpx/            The only HTTP client: retries, backoff, Retry-After, optional rate.Limiter.
  ui/               TTY detection, huh prompts, tables, JSON, progress bars, Line/PathLine.
examples/           config.yml (embedded; written by `mangathr config init`).
ent/                Generated ORM. Only ent/schema/*.go is hand-written.
```

Progress lines (`update`, `sync`, `convert`, `download`) put fixed-width parts (status, sizes) first and the name last, and go through `ui.Line` (or `ui.PathLine` for paths) so only the name is shortened to the terminal width; off a terminal nothing is cut. Errors get their own line, in full.

Commands that write to the database (`update`, `sync`, `track`, `untrack`) call `App.Lock` just before writing (after any prompts, so an open interactive session never blocks a cron run), which fails fast if another run holds it. `update` marks each chapter seen as soon as it is on disk (`DownloadOpts.Seen`), with a context detached from cancellation (`core.Detached`), so an interrupted run never leaves files the database doesn't know about. Use `core.Detached` for any write that must survive SIGTERM.

Errors are plain `error`s returned up to `main`, which prints them and exits 1 (130 on interrupt). Never call `os.Exit` or `log.Fatal` below `main`. Logging uses `log/slog` (stderr); user-facing progress goes to `App.Out` (stdout, or `io.Discard` under `--json`).

## Database compatibility (hard invariants)

v3 must keep reading v2 databases. Don't break these without a migration:

- `ent/schema` fields stay as they are (additive, optional changes only).
- `Manga.Source` stores the source's **Display** name (`Mangadex`, `Cubari`, `MangaPlus`). Never change a Display name.
- Chapter/manga ID formats are pinned by tests: MangaDex UUIDs; Cubari `provider~slug` and `provider~slug~num~group`; MangaPlus decimal IDs.
- `Manga.Mapping` (the directory name) is used verbatim by `update`, never re-cleaned.

## Adding a source

1. Create `internal/source/<name>/` with a type implementing `source.Source` (Search, Lookup, Chapters, Pages, Settings). It must be safe for concurrent use (`update -j`).
2. Its config struct embeds `source.Common` with `yaml:",inline"` (template + groups). Decode with `config.Decode(n, &cfg)` onto defaults; `n` may be nil.
3. In `init()`: `source.Register(source.Info{Name: "<name>", Display: "<Name>", New: New})`.
4. Add a blank import to `internal/source/all/all.go`.
5. Optional capabilities: implement `source.Trackable` (only some manga trackable) or `source.Connection` (account sync, used by `mangathr sync`).
6. A `source.Page` may set `Decode` (transform bytes, e.g. decrypt) or `Fetch` (download it yourself with the given `download.retries`, e.g. MangaDex@Home reporting); otherwise the downloader GETs `URL`.
7. Put rate limits in the source's own `httpx.Client` (`httpx.New(rps, retries)`), not in the downloader.
8. Add an httptest-based test that pins the ID formats.
9. Document its config in README "Sources" and `examples/config.yml`.

Nothing else needs to change: config validation, `sources`, `search`, `download`, `track`, `update` and `sync` all pick it up from the registry.

## Adding a metadata agent

1. Add a file in `internal/metadata/` with `func init() { Register("<name>", Agent{File, Ext, Render}) }`.
2. Document it in README "Metadata" and the `agent:` comment in `examples/config.yml`.

## Adding a hook type

1. Add a constructor `func(n *yaml.Node) (hook.Sender, error)` in `internal/hook/` and `Register("<type>", …)` in `init()`.
2. Its config struct embeds `hook.Common` with `yaml:",inline"`. Parse templates in the constructor with `hook.Template` so mistakes surface when the config loads.
3. Implement only `Send(ctx, data any)`. The dispatcher handles events, aggregation and error policy. `data` is a `hook.Context` or a `hook.Aggregate`.
4. Document it in README "Hooks".

Template funcs available to every hook (`bytes`) live in `funcs` in `hook.go`.

New **events** go in the `events` list in `hook.go` and are fired from `core`.

## Conversion

`download.convert` is generic: mangathr knows no encoder flags. One `convert.Converter` lives on `core.App` and is shared by the downloader and `mangathr convert`, so `workers` caps encoders process-wide. Don't create a second Converter. `mangathr convert` reads pages on demand (`openChapter`); never load a whole chapter into memory, since volumes can be hundreds of MB. Tests fake the encoder with `sh -c` (download, core) or by re-executing the test binary (convert).

## Conventions

- Configurable pieces own their config struct and defaults and decode their own `yaml.Node`; `config` never imports a plugin package. Only core settings (database, download, update, logLevel) live in `config.Config`.
- Prefer the stdlib. Don't add a dependency for something a few lines can do.
- Tests are table-driven or use `httptest`; `core` tests use a fake source registered in the test file. Run `make test` before committing.

## Releasing

Every time you tag or release a version, open a PR in [`browningluke/homebrew-tap`](https://github.com/browningluke/homebrew-tap) that updates `tag` and `revision` (the tagged commit's full SHA):

- v3 releases: `Formula/mangathr.rb`
- v2 releases: `Formula/mangathr@2.rb`

If both change, open one PR for each, so the tap's CI doesn't install both at once.

## Keeping This File Up-to-Date

Update this file when you add a source, metadata agent, hook type or event; when you change the build, config loading or the DB invariants above; or when you introduce a new extension point. Stale instructions are worse than none.
