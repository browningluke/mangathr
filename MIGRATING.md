# Migrating from v2 to v3

**Your database keeps working.** v3 opens v2 SQLite and Postgres databases as they are. Tracked series, already-downloaded chapters, directory mappings and group filters all carry over, and the one missing column (`excluded_groups`, on very old databases) is added automatically. The default SQLite path is `db.sqlite` beside the config file, which for the default config path is unchanged (`~/.config/mangathr/db.sqlite`). If you point v3 at a config file in another folder (`--config` / `MANGATHR_CONFIG`), set `database.sqlite.path` to keep using your existing database.

The CLI and the config file did change. Here's what to update.

## Commands

| v2 | v3 |
|---|---|
| `download -s SOURCE QUERY` | `download SOURCE QUERY` (plus `--chapters`, `--latest`, `--all` to skip the picker) |
| `register -s SOURCE QUERY` | `track SOURCE QUERY` (add `-y` to skip confirmation; `--from N` / `--all` to backfill) |
| `register` → Customize → Change mapping | `track … --dir NAME` |
| `register` → Customize → Filter / Exclude groups | `track … --group G` / `--exclude-group G` |
| `manage list [-s SOURCE] [QUERY]` | `list [--source SOURCE] [FILTER]` |
| `manage delete -s SOURCE TITLE` | `untrack TITLE` (or no args to pick from a list) |
| `manage` (menu) | `list` / `untrack` |
| `update` | `update` (now takes `[title\|id]...`, `-j N`, `--json`; exits 1 on failures) |
| `config -p` / `-s` / `-e` | `config path` / `config show` / `config edit` (plus `config init`) |
| `version` | `--version` |
| `--override a.b=c` | `--set a.b=c` (repeatable), or env `MANGATHR_A_B=c` |
| — | `search`, `sync`, `sources`, `convert` (new) |

The source is now a positional argument. Names are case-insensitive: `mangadex`, `cubari`, `mangaplus`.

## Config file

| v2 key | v3 key |
|---|---|
| `downloader.*` | `download.*` (renamed section) |
| `downloader.output.path` | `download.path` |
| `downloader.output.updatePath` | `download.updatePath` |
| `downloader.output.zip: true/false` | `download.format: cbz/dir` |
| `downloader.output.filenameTemplate` | `download.template` |
| `downloader.simultaneousPages` | `download.pages` |
| `downloader.pageRetries` | `download.retries` |
| `downloader.delay.page` | `download.pageDelay` |
| `downloader.delay.chapter`, `downloader.delay.updateChapter` | removed: each source now rate-limits its own API calls |
| `downloader.dryRun` | removed: use `--dry-run` |
| `downloader.metadata.*` | `download.metadata.*` (`json` and `external`/`both` now actually work; `none` is new) |
| `database.createDatabase` | `database.postgres.createDatabase` |
| `database.postgres.port: "5432"` | `database.postgres.port: 5432` (a number) |
| `sources.*.filenameTemplate` | `sources.*.template` |
| `sources.mangadex.ratingFilter` | `sources.mangadex.ratings` |
| `sources.mangadex.languageFilter` | `sources.mangadex.languages` |
| `sources.mangadex.syncDeletions` | `sources.mangadex.account.prune` (used by `mangathr sync`) |
| `sources.mangaplus.language: 0` | `sources.mangaplus.language: english` (also spanish, french, indonesian, portuguese, russian, thai) |
| `sources.mangaplus.imageQuality` | `sources.mangaplus.quality` |
| `sources.mangaplus.split: "no"/"yes"` | `sources.mangaplus.split: false/true` |

Unknown keys are now an error rather than being silently ignored, so leftover v2 keys are reported by name. Run `mangathr config show` to check.

### Hooks

Hooks are now a single list, and each entry has a `type`:

```yaml
# v2                                   # v3
hooks:                                 hooks:
  discord:                               - type: discord
    - name: x                              name: x
      ...                                  ...
  webhook:                               - type: webhook
    - webhookURL: https://…                url: https://…            # renamed
      requestType: POST                    method: POST              # renamed
      headers: '{"A": "b"}'                headers: {A: b}           # a map; values are templates
  subcommand:                            - type: exec                # renamed
    - command: …                           command: …
```

Webhook `successCode` now defaults to "any 2xx" rather than exactly 200. `update.error` events now fire even when `fireIfEmpty` is false.

## Docker

The image no longer detects that it's running in a container. It sets `MANGATHR_CONFIG=/config/config` and `MANGATHR_DATA=/data`, and the SQLite database defaults to `db.sqlite` beside the config file, so the paths are the same as before and existing volume mounts keep working. These are defaults: paths set in the config file win. In `docker-compose.yml`, the command stays `update`.

There are now two images: `mini` (what `latest` points to, the same distroless image as before) and `jxl` (adds `cjxl` for page conversion). Until v3 is released, v3 images are only published as `v3`, `v3-mini` and `v3-jxl`, so `latest` keeps serving v2.

## New in v3

- `download.convert` + `mangathr convert`: re-encode pages with your own encoder (e.g. lossless JPEG XL). See the README's Conversion section.
- `search`, `sync`, `sources`, `--json`, `update -j`.

## Removed

- Cubari's **mangasee** provider (the site shut down). Series tracked through it fail on `update` with a message to untrack them.
