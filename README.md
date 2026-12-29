# 📦 mangathr
[![Go Report Card](https://goreportcard.com/badge/github.com/browningluke/mangathr)](https://goreportcard.com/report/github.com/browningluke/mangathr)
![docker build](https://github.com/browningluke/mangathr/actions/workflows/docker-publish.yml/badge.svg)

**mangathr** downloads manga chapters from online sources (see [Sources](#sources)) into CBZ archives or directories, with metadata (ComicInfo or JSON). Track a series and `mangathr update` fetches new chapters as they are released, ideal for cron or a container next to [Komga](https://github.com/gotson/komga).

```
$ mangathr track mangadex "official test manga"
$ mangathr update
```

> Upgrading from v2? See [MIGRATING.md](MIGRATING.md). Your existing database keeps working.

- [Installation](#installation)
- [Usage](#usage)
- [Configuration](#configuration)
- [Sources](#sources)
- [Hooks](#hooks)
- [Databases](#databases)
- [Metadata](#metadata)
- [Conversion](#conversion)
- [Branch status](#branch-status)

## Installation

```
$ brew install browningluke/tap/mangathr                       # Homebrew
$ go install github.com/browningluke/mangathr/v3/cmd/mangathr@latest   # Go
```

Pre-built binaries for common UNIX OS/arch combinations are on the [releases](https://github.com/browningluke/mangathr/releases) page. They have no external dependencies.

**Docker**: images are on [Docker Hub](https://hub.docker.com/r/browningluke/mangathr) and [ghcr.io](https://github.com/browningluke/mangathr/pkgs/container/mangathr). Mount `/config` (config file and SQLite database) and `/data` (downloads). The image sets `MANGATHR_CONFIG=/config/config`, `MANGATHR_DATA=/data` and `MANGATHR_DATABASE_SQLITE_PATH=/config/db.sqlite`. Environment variables override the config file, so in the image `download.path` and `database.sqlite.path` from the file are ignored; change the paths by setting those variables instead. There's an example [docker-compose.yml](docker/production/docker-compose.yml).

| Image | Contents | Tags (moving) | Tags (pinned) |
|---|---|---|---|
| mini | Distroless, mangathr only (smallest) | `latest`, `mini` | `3.0.0`, `3.0.0-mini`, `sha-abc1234`, `sha-abc1234-mini` |
| jxl | Alpine + `cjxl`/`djxl` for [Conversion](#conversion) | `jxl` | `3.0.0-jxl`, `sha-abc1234-jxl` |

`latest`, `mini` and `jxl` only move when a version is released. Branch builds are tagged `<branch>`, `<branch>-mini` and `<branch>-jxl`, so pre-release v3 images are `v3` / `v3-jxl`.

To build from source: `docker build -f docker/build/Dockerfile .` (mini), or add `--target jxl`. Add `--build-arg COMMIT=$(git rev-parse --short HEAD)` to stamp the commit in `--version`.

**From source**: `make build` (binary in `./bin`), `make test`.

## Usage

```
mangathr download <source> <query|url|id>   Download chapters once, without tracking
mangathr search   <source> <query>          Search a source and print IDs
mangathr track    <source> <query|url|id>   Track a manga so update downloads new chapters
mangathr untrack  [title|id]...             Stop tracking (downloaded files are kept)
mangathr list     [filter]...               List tracked manga
mangathr update   [title|id]...             Download new chapters of tracked manga
mangathr sync                               Track the manga your source accounts follow
mangathr convert  <path>...                 Re-encode downloaded chapters (see Conversion)
mangathr config   path|show|init|edit       Manage the config file
mangathr sources                            List sources and what they support

Global flags:
  --config PATH      config file (default $MANGATHR_CONFIG, else $XDG_CONFIG_HOME/mangathr/config,
                     else ~/.config/mangathr/config)
  --set key=value    override a config value, e.g. --set download.format=dir (repeatable)
  -l, --log-level    debug|info|warn|error|off
```

Every command works non-interactively. When something is missing or ambiguous and you're in a terminal (several search results, no chapters chosen), mangathr asks. Otherwise it fails with a message saying which flag to use. Run `mangathr <command> --help` for all flags.

### Examples

```sh
# Download: pick chapters interactively, or choose with flags
mangathr download mangadex "official test manga"
mangathr download mangadex f9c33607-9180-4ba6-b85c-e4b5faee7192 --latest 5
mangathr download cubari https://cubari.moe/read/gist/abc/ --chapters 1-10,12.5,20-
mangathr download mangaplus "one piece" --all --exclude-group "Some Group" --dry-run

# Track: by default, only chapters released from now on are downloaded
mangathr track mangadex https://mangadex.org/title/f9c33607-9180-4ba6-b85c-e4b5faee7192
mangathr track mangadex <id> --from 100 -y       # also backfill chapters >= 100
mangathr track mangadex <id> --all --dir "Custom Folder" --group "Preferred Scans" -y

# Update: from cron or Docker; exits 1 if anything failed
mangathr update
mangathr update -j 4 --json > report.json   # -j > 1: lines are prefixed with the manga's title
mangathr update "berserk" --dry-run
mangathr update --sync              # run sync first, then update (one cron job)

# Manage
mangathr list --source mangadex
mangathr untrack                     # pick from a list
mangathr untrack berserk -y
```

## Configuration

Run `mangathr config init` to write a commented [example config](examples/config.yml) to the default path. Every key is optional. `mangathr config show` prints the effective config with secrets redacted.

Values are resolved in this order, last wins:
1. Defaults.
2. The config file. A value can read an environment variable with `${VAR}` (an unset `VAR` is an error), e.g. `webhookURL: ${DISCORD_WEBHOOK}`. This is how hooks, which env vars and `--set` can't reach, get secrets. Write `$${VAR}` for a literal `${VAR}`. The `args` and `env` of `exec` hooks are not expanded, so shell variables there reach the shell as written (the command inherits mangathr's environment anyway). `config show` masks every value that came from a `${VAR}`.
3. `MANGATHR_*` environment variables. The path is uppercased with `_` between levels: `MANGATHR_DATABASE_POSTGRES_PASSWORD` sets `database.postgres.password`, and `MANGATHR_LOGLEVEL` (or `MANGATHR_LOG_LEVEL`) sets `logLevel`. There are two shortcuts: `MANGATHR_DATA` sets `download.path`, and `MANGATHR_CONFIG` picks the config file. Variables that don't name a config key, and anything inside `hooks`, are ignored (logged at `debug`), so most Kubernetes service variables such as `MANGATHR_POSTGRESQL_PORT` don't break loading. A Service whose name maps onto a real key still can (`mangathr-database-postgres` injects `MANGATHR_DATABASE_POSTGRES_PORT=tcp://…`); set `enableServiceLinks: false` on the pod to rule this out.
4. `--set key=value` flags. Lists are written as `--set sources.mangadex.languages=[en,fr]`.

If the config file is missing, mangathr runs on defaults and logs it (a warning when the path came from `--config` or `MANGATHR_CONFIG`, e.g. a mis-mounted `/config`).

```yaml
logLevel: warn
database:   { driver: sqlite, ... }     # see Databases
download:
  path: ./mangathr                      # where `download` writes
  updatePath: ""                        # where `update` writes (empty = path)
  format: cbz                           # cbz | dir
  template: "{num:3} - Chapter {num}{title: - <.>}{groups: [<.>]}{converted: (<.>)}"
  pages: 2                              # pages fetched in parallel per chapter
  retries: 5
  pageDelay: 50ms
  cleanupOnError: true
  metadata: { agent: comicinfo, location: internal }
  convert: { command: "", ... }         # see Conversion
update:
  concurrency: 1                        # manga checked in parallel (update -j)
sources: { ... }                        # see Sources
hooks: [ ... ]                          # see Hooks
```

### Filename templates

A template is text containing `{var}` or `{var:prefix<.>suffix}` blocks. `<.>` is replaced by the value, and the whole block disappears when the value is empty. `{num:3}` zero-pads the chapter number's integer part (`2.5` → `002.5`).

| Variable | Example |
|---|---|
| `source` | `Mangadex` |
| `manga` | `Berserk` |
| `num` | `2.5` |
| `lang` | `fr` |
| `title` | `This is an example chapter` |
| `groups` | `Group 1, Group 2` |
| `converted` | `jxl`: the converted pages' extension (`download.convert.ext`), set only when at least one page of the chapter was converted |

```
"{num:3} - Chapter {num}{title: - <.>}{groups: [<.>]}{converted: (<.>)}"  →  002.5 - Chapter 2.5 - This is an example chapter [Group 1, Group 2].cbz
                                                                            or  … [Group 1, Group 2] (jxl).cbz with conversion
```

If two different chapters would get the same name, the later one gets a short ID suffix (`… [1f919700].cbz`) rather than being skipped.

## Sources

| Source | URL | Download | Track | Account sync |
|---|---|:-:|:-:|:-:|
| `mangadex` | https://mangadex.org/ | ✓ | ✓ | ✓ |
| `cubari` | https://cubari.moe/ | ✓ | gist & imgchest only | ✗ |
| `mangaplus` | https://mangaplus.shueisha.co.jp/ | ✓ | ✓ | ✗ |
| `kmanga` | https://kmanga.kodansha.com/ | free chapters | ✓ | ✗ |

Every source accepts `template` (overrides `download.template`) and `groups: {include: [...], exclude: [...]}`, which apply to both download and update.

### MangaDex

Queries can be a title, a manga or chapter URL, or a manga UUID. `ratings` filters title searches only: a manga you pick by URL or UUID, or that `sync` tracks, gets all its chapters whatever its rating. As MangaDex asks of clients, each image fetched from a MangaDex@Home server is reported (success, size, time) to `api.mangadex.network`.

```yaml
sources:
  mangadex:
    languages: [en]
    ratings: [safe, suggestive, erotica]   # + pornographic; title search only
    dataSaver: false
    account:                    # for `mangathr sync`
      clientId: ""              # personal API client: https://mangadex.org/settings (API Clients)
      clientSecret: ""
      username: ""
      password: ""
      prune: false              # also untrack manga you no longer follow (or that left your lists)
      lists: []                 # MDList IDs or URLs; when set, sync these instead of your follows
```

`mangathr sync` tracks every manga your account follows that isn't tracked yet. As with `track`, existing chapters are marked as seen. With `prune` (or `sync --prune`), manga you've unfollowed are untracked. `update --sync` runs a sync before every update, so one scheduled command does both. If the sync fails, the update still runs, and the command exits 1. With `--json`, the output becomes `{"sync": [...], "update": [...]}`.

To sync a hand-picked set instead of your whole follow list, make an MDList (e.g. one called "mangathr") and put its ID or URL in `lists`. Every manga in any of the lists is synced, and your follows are ignored. Public lists need no account; a private list needs the `account` credentials of its owner.

### Cubari

Queries are URLs: `cubari.moe/read/<provider>/<slug>` (gist, imgchest, imgur, nhentai), or direct `imgur.com/a/…` or `nhentai.net/g/…` links.

### MangaPlus

Queries can be a title, a `…/titles/<id>` URL or a numeric ID.

```yaml
sources:
  mangaplus:
    language: english       # english | spanish | french | indonesian | portuguese | russian | thai
    quality: super_high     # super_high | high | low
    split: false            # split double-page spreads
```

### KManga

Queries can be a title, a `…/title/<id>` (or episode) URL or a numeric ID (a number that is no title ID is searched as a title). Only chapters readable without an account are listed; paid ones appear as new once they turn free. Pages are served scrambled, so each is reassembled and re-encoded.

```yaml
sources:
  kmanga:
    lossless: false         # true: save pages as PNG (~4.5× bigger) instead of JPEG quality 95
```

## Hooks

Hooks run on events during `download` and `update`. String fields are Go [`text/template`](https://pkg.go.dev/text/template)s, which are checked when the config loads.

| Event | Fires when |
|---|---|
| `download.chapter` | A chapter is downloaded (`download` and `update`) |
| `update.success` | A tracked manga is checked without errors |
| `update.error` | Checking or downloading a tracked manga failed |

Every hook has these fields:

| Field | Default | Description |
|---|---|---|
| `type` | — | `discord`, `webhook` or `exec` (required) |
| `name` | — | Shown in logs (required) |
| `on` | — | Events to fire on (required) |
| `aggregate` | `false` | Collect events and fire once at the end of the run |
| `abortOnError` | `false` | A failing hook fails the chapter or run (the chapter's file is kept and marked seen, so it isn't downloaded again) |
| `fireIfEmpty` | `false` | Also fire when no chapters were downloaded (error events always fire) |

Template data for a single event:
```
.Event  .Manga.Title  .Manga.Source
.Chapter.Num  .Chapter.Title  .Chapter.Path  .Chapter.Lang  .Chapter.Groups  .Chapter.Count
.Chapter.SizeBefore  .Chapter.SizeAfter   (page bytes before/after conversion; update.success: the manga's totals)
.Error.Message        (only on update.error; check with {{ with .Error }})
```
With `aggregate: true`, templates get `.Items` (a list of the above) plus `.ChapterCount`, `.ErrorCount`, `.MangaCount`, `.SizeBefore`, `.SizeAfter` and `.Event`. `.Items` lists only events that downloaded something or failed; the counts cover every event (`.MangaCount` is every manga checked). Format sizes with `{{ bytes .SizeAfter }}` (→ `2.6 MB`).

Discord caps an embed description at 4096 characters and a message at 2000. Longer ones are cut at a line break and end with `…and N more` (N lines dropped). With `embed: false`, `template.message` is required and the embed fields are ignored; with `embed: true`, `template.message` is ignored.

```yaml
hooks:
  - type: discord
    name: Discord summary
    on: [update.success, update.error]
    aggregate: true
    webhookURL: https://discord.com/api/webhooks/...
    embed: true               # false: send template.message as plain text
    template:
      title: mangathr
      description: |
        {{ range .Items }}• **{{ .Manga.Title }}**: {{ .Chapter.Count }} new{{ with .Error }} ({{ .Message }}){{ end }}
        {{ end }}
      color: 5814783
      footer: ""

  - type: webhook
    name: My API
    on: [download.chapter]
    url: https://example.com/hook
    method: POST              # GET | POST | PUT | PATCH
    successCode: 0            # 0 = any 2xx
    body: '{"manga": "{{ .Manga.Title }}", "path": "{{ .Chapter.Path }}"}'
    headers:
      Authorization: Bearer TOKEN

  - type: exec
    name: Post-process
    on: [download.chapter]
    abortOnError: true
    command: /usr/local/bin/post-process.sh
    args: ["{{ .Chapter.Path }}"]
    env:
      MANGA_TITLE: "{{ .Manga.Title }}"
```

## Databases

| Database | Supported |
|---|:-:|
| SQLite | ✓ |
| PostgreSQL | ✓ |

```yaml
database:
  driver: sqlite                # sqlite | postgres
  autoMigrate: true             # sqlite always migrates
  sqlite:
    path: ~/.config/mangathr/db.sqlite   # $XDG_CONFIG_HOME/mangathr/db.sqlite if that's set
  postgres:
    host: 127.0.0.1
    port: 5432
    user: mangathr
    password: ""                # required
    dbName: mangathr
    sslMode: disable            # disable | allow | prefer | require | verify-ca | verify-full
    opts: ""                    # extra "key=value" connection options
    createDatabase: true
```

For example, to point a single run at Postgres:
```sh
MANGATHR_DATABASE_POSTGRES_PASSWORD=secret mangathr --set database.driver=postgres --set database.postgres.host=db update
```

### Overlapping runs

`update`, `sync`, `track` and `untrack` take a lock on the database before they write (`track`/`untrack` only after you confirm), so only one of them runs at a time. A second run fails straight away with "another mangathr run is using the database". With SQLite the lock is `<sqlite.path>.lock`, and it is released if the process dies. With Postgres it's a session advisory lock, so it also covers runs on other hosts and pods, with caveats: it doesn't work behind PgBouncer in transaction pooling mode, it is silently lost if the connection drops mid-run, and after a node is hard-killed the server may keep holding it until TCP keepalive notices the dead connection. `--dry-run`, `list`, `search` and `download` (which doesn't use the database) don't lock.

`update` marks each chapter seen as soon as it's on disk. If a run is stopped (Ctrl-C, SIGTERM, a Kubernetes eviction), the next run picks up where it left off without downloading duplicates. Pending hook summaries are still sent, with a 10 s limit.

In Kubernetes, also set `concurrencyPolicy: Forbid` on the CronJob, so a slow run isn't joined by the next one. Don't rely on the Postgres lock alone for this.

Two tracked manga that share a directory (e.g. the same title from two sources) mix their chapters. `track` and `sync` warn when this happens; give one of them `--dir`.

## Metadata

`download.metadata.agent` selects the format, and `location` controls where it goes: `internal` (inside the CBZ or directory), `external` (beside it, as `<chapter>.ComicInfo.xml` / `<chapter>.json`) or `both`. Set the agent to `none` to disable metadata.

- **comicinfo**: writes `ComicInfo.xml` ([format](https://anansi-project.github.io/docs/comicinfo/intro)), which Komga reads.
  ```xml
  <ComicInfo>
    <Title>Chapter 1 - This is an example chapter</Title>
    <Series>Berserk</Series>
    <Number>1</Number>
    <Web>https://mangadex.org/chapter/{CHAPTER-ID}</Web>
    <Year>2022</Year><Month>07</Month><Day>22</Day>
    <Editor>Group 1, Group 2</Editor>
    <PageCount>42</PageCount>
    <LanguageISO>en</LanguageISO>
  </ComicInfo>
  ```
- **json**: writes `metadata.json` with the series, source, title, page count and every chapter field.

## Conversion

mangathr can run every page through an image encoder before storing it, e.g. to shrink a library with lossless JPEG XL. **Encoders aren't bundled:** install the one you want (`cjxl` from libjxl, `avifenc` from libavif, `cwebp` from libwebp) and point `download.convert.command` at it. Any tool that takes an input path and an output path works.

```yaml
download:
  convert:
    command: cjxl
    args: ["-e", "9", "--lossless_jpeg=1", "-d", "0", "--num_threads={threads}", "{in}", "{out}"]
    ext: .jxl
    inputs: [.jpg, .png]   # ["*"] = every page; pages already in `ext` are never re-encoded
    workers: 2             # encoders running at once, across the whole process
    threads: 2             # substituted into {threads}; cores used ≈ workers × threads
    onError: fail          # fail | keep_original
    keep: always           # always | smaller
```

| Target | command | args | ext | Notes |
|---|---|---|---|---|
| JPEG XL, lossless | `cjxl` | `-e 9 --lossless_jpeg=1 -d 0 --num_threads={threads} {in} {out}` | `.jxl` | JPEGs are recompressed losslessly (`djxl` restores the original file byte-for-byte), typically 15–20% smaller. |
| AVIF, lossless | `avifenc` | `--lossless -s 4 -j {threads} {in} {out}` | `.avif` | Use `inputs: [.png]`: lossless AVIF of a JPEG is usually larger. |
| WebP, lossless | `cwebp` | `-lossless -z 9 -mt {in} -o {out}` | `.webp` | Use `inputs: [.png]`, for the same reason. |

- **Errors:** `onError: fail` (default) fails the chapter when the encoder errors or writes nothing. `update` retries it on the next run. `keep_original` stores the original page instead.
- **Size:** `keep: always` (default) stores the encoder's output even if it's larger. `smaller` keeps the original page whenever the output isn't smaller.
- **CPU:** `workers` caps how many encoders run at once across the whole process, including `update -j`. `threads` is passed through `{threads}` to tools that support it.
- **Stats:** `download`, `update` and `convert` print the savings per chapter and for the whole run, e.g. `96.3 MB → 61.0 MB (-37%), saved 35.3 MB`. These are also included in `--json` output (`size`) and in hooks (`.Chapter.SizeBefore` / `.SizeAfter`, `{{ bytes … }}`).
- **Readers:** check that your reader supports the format before converting a library.
- **File names:** the default template ends in `{converted: (<.>)}`, so a chapter with at least one converted page is named `… (jxl).cbz` (`(avif)`, `(webp)`: it follows `ext`). A chapter where every page failed or came out larger keeps the plain name. A chapter already on disk under either name counts as downloaded.

**Existing chapters:** `mangathr convert <path>...` applies the same settings to cbz files and chapter directories already on disk. You can pass a folder, which is searched. A folder counts as a chapter only if it holds images and no cbz files or subfolders, so a series folder with a `cover.jpg` beside its chapters is searched, not converted (its loose images are left as they are). A folder of images whose subfolder isn't itself a chapter is left alone and reported (`left N loose image(s) in …: has subfolder …`). The OS and NAS caches `@eaDir`, `.thumbnails` and `.@__thumb` don't count as subfolders, and they aren't kept when the chapter is rebuilt. Each chapter is rebuilt beside the original and only swapped in once every page succeeded. If a run is killed while swapping a chapter directory (leaving `<chapter>.old` and `<chapter>.part`), the next run puts the original back from `<chapter>.old` and says so; `--dry-run` only reports it. `ComicInfo.xml` and other non-image files are copied as they are. Pages already converted are skipped, so re-running is safe. A chapter where every page was kept (`keep: smaller`, `keep_original`) is left untouched and shown as `(kept original)`, though those pages are encoded again on the next run. Pages are read only as they are encoded, so memory depends on `workers`, not on how big a chapter or volume is. Use `--dry-run` to see what would change.

By default chapters keep their names. With `--rename`, every chapter that ends up with at least one page in the target format (converted now or earlier) gets the template's `{converted}` block appended, e.g. `… [Group].cbz` → `… [Group] (jxl).cbz`, along with its external metadata file. Names that already have it (at the end, or before a trailing ` [id]` that `update` adds to tell apart chapters with the same name) aren't changed, a name too long to fit is shortened before the block and any ` [id]` rather than losing them, and an existing file is never overwritten. `download` and `update` recognise renamed chapters, so they aren't fetched again. `--rename` uses the global `download.template`, not a source's own `template`: `convert` works on paths and doesn't know which source a folder came from.

The paths you give are always resolved, even if they are symlinks. Symlinks found while searching them are skipped, unless you pass `--follow-symlinks` (`-L`). Then symlinked folders are searched (each once, so loops are safe), and a symlinked cbz is converted at its real location rather than replacing the link.

```sh
mangathr convert ~/manga --dry-run
mangathr convert ~/manga/Berserk --set download.convert.workers=4
mangathr convert ~/staging --rename
```

**Docker:** use the `:jxl` image, which includes `cjxl` and `djxl` (see [Installation](#installation)). Conversion still stays off until you set `download.convert.command: cjxl`. For other encoders, build on top of it: `FROM browningluke/mangathr:jxl` + `RUN apk add --no-cache libavif-apps libwebp-tools`.

## Branch status

| Version | Branch | Status | Deprecated | Maintenance |
|---|---|---|---|---|
| v3 | [`v3`](https://github.com/browningluke/mangathr/tree/v3) | **Active** | - | New features, bug fixes and security updates |
| v2 | [`v2`](https://github.com/browningluke/mangathr/tree/v2) | Maintenance | 2026-05-24 | Security updates only, no new features |
| v1 | [`v1`](https://github.com/browningluke/mangathr/tree/v1) | Deprecated | 2023-04-07 | None, upgrade to v3 |
| v0 (TypeScript) | [`v0`](https://github.com/browningluke/mangathr/tree/v0) | Deprecated | 2024-07-25 | None, upgrade to v3 |

`v0` and `v1` stay available, but will not receive any further updates.
