# Backlog

From a full code review on the v3 branch (2026-12-29). Line numbers are as of commit 8a21524.

## Bugs

### Data loss / duplicate downloads

- [ ] **B1. Killed `update` re-downloads as duplicates.** Seen chapters are recorded only after the whole manga finishes, using the run's context. After SIGTERM or eviction that context is cancelled, so the write fails. The next run finds the files on disk, treats them as different chapters, and downloads `[id]` copies. `Hooks.Flush` is lost the same way. `internal/core/update.go:102-112`, `internal/core/core.go:159`, `cmd/mangathr/update.go:58`. Fix: see I1.
- [ ] **B2. A chapter written to disk but then failed is duplicated next run.** If the metadata write or an `abortOnError` hook fails after the `.cbz` is in place, the chapter is never marked seen. Same `[id]` duplicate as B1. `internal/download/download.go:114-122`, `internal/core/core.go:212-215`. Fix: mark seen if the file is in place, and report the error separately.
- [ ] **B3. `convert` deletes subfolders of folder chapters.** `isChapterDir` accepts folders that contain subfolders. `openChapter` skips those subfolders, and `swap` then runs `RemoveAll` on the original. `internal/core/convert.go:238,351,384`. Fix: copy subfolders across, or refuse folders that have any.
- [ ] **B6. An interrupted folder `swap` strands the chapter.** A kill between the two renames leaves only `path.old` and `path.part`. `findChapters` skips both, so nothing recovers them. `internal/core/convert.go:384-393`. Fix: on startup, rename a lone `.old` back.
- [ ] **B5. Folder collisions race.** Two tracked manga that clean to the same folder (e.g. the same title on MangaDex and MangaPlus) both write the same `.part` under `-j`. Overlapping cron runs cause the same race, plus duplicate DB rows. `internal/core/track.go:49-55`, `internal/download/download.go:224`. Fix: see I2.

### Config / env

- [ ] **B12. Capitalised source key is silently ignored.** `sources: {MangaDex: …}` passes validation (case-insensitive), but the lookup is by the exact lowercase name. `internal/core/core.go:51-60`. Fix: lowercase the `Sources` map keys on load.
- [ ] **B13. `config show` leaks secrets.** Redaction only matches keys containing password, secret, token or url. Hook `headers` (e.g. Authorization), exec `env`, and `postgres.opts` are printed in clear. `internal/config/node.go:146-156`. Fix: redact all `headers`/`env`/`opts` values.
- [ ] **B14. Docker env overrides the config file.** The image sets `MANGATHR_DATA` and `MANGATHR_DATABASE_SQLITE_PATH`, and env wins, so `download.path` / `sqlite.path` in the file are ignored. This isn't documented. `docker/build/Dockerfile:30-32,39-41`. Fix: document it, or set the defaults some way other than env.
- [ ] **B15. Hooks can't be set via env or `--set`.** `Set` fails on lists, but the example config says any key can be set. As a result, a Discord URL can't come from a k8s Secret. `internal/config/node.go:111`, `examples/config.yml:2`. Fix: see I8, or fix the docs.
- [ ] **B16. An env or `--set` value starting with `[` is parsed as a YAML list.** For example, a password `[xK9…` fails to load. `internal/config/node.go:100-106`. Fix: only parse as YAML when the target field is a list.
- [ ] **B17. Log-level names aren't checked.** `MANGATHR_LOG_LEVEL` is silently ignored (only `MANGATHR_LOGLEVEL` works), and `-l verbose` silently becomes warn. `internal/config/config.go:164`, `cmd/mangathr/main.go:101-104`. Fix: reject unknown levels.
- [ ] **B19. k8s service-link vars still break loading.** A Service named `mangathr-database` injects `MANGATHR_DATABASE_PORT=tcp://…`, and the skip only checks the first segment. `internal/config/config.go:164`. Fix: skip vars whose full path doesn't decode, or see I12.
- [ ] **B4. Postgres DSN isn't quoted.** A password containing a space or `'` breaks the connection. `internal/store/store.go:88-91`. Fix: quote and escape the values, or use a `postgres://` URL with `url.UserPassword`.

### Behaviour

- [ ] **B18. Synced pornographic manga never download.** `sync` lists all ratings, but `Chapters` filters by `cfg.Ratings`, so these manga get 0 chapters forever with no error. `internal/source/mangadex/mangadex.go:177`, `account.go:113`. Fix: warn at sync, or skip the rating filter for tracked IDs.
- [ ] **B7. Discord summary over 4096 characters is rejected.** `update.success` buffers every manga checked, including "0 new", so around 100 manga gets a 400 and the summary is lost. `internal/core/update.go:118-121`, `internal/hook/hook.go:138-141`, `examples/config.yml:91`. Fix: see I3.
- [ ] **B8. `update.error` reports a count of 0 on partial success.** It fires before `Chapter.Count` is set. `internal/core/update.go:115-116`.
- [ ] **B9. `convert --rename` fails every run on long names.** `Clean` caps names at 200 bytes and cuts the tag off, so the rename target equals the source. `internal/core/convert.go:131-135`. Fix: truncate the stem, not the tag.
- [ ] **B10. A renamed chapter isn't recognised by `download`.** `--rename` appends `(jxl)` after the `[id]` suffix, while download puts it before. `ConvertedBlock` also ignores per-source `template`. `internal/core/convert.go:60,131`, `internal/download/download.go:55`.
- [ ] **B11. `Retry-After` is uncapped.** One `Retry-After: 3600` makes a cron run sleep an hour per attempt. `internal/httpx/httpx.go:144-155`. Fix: cap it (e.g. 5m), and fail beyond that.
- [ ] **B20. Cubari links look malformed (unverified).** The gist `<Web>` link is `/read/gist/<slug>/<volume>/<num>` but should be chapter/page. imgchest is missing `/p/`. `internal/source/cubari/cubari.go:38,153`.
- [ ] **B24. Minor:**
  - `update -j -1` runs with no limit.
  - `update --json` with nothing tracked prints nothing instead of `[]`.
  - MangaPlus chapter `Lang` comes from the config, not the title (`mangaplus.go:157`).
  - The README's default config path ignores `$XDG_CONFIG_HOME`, and `config init` writes `~/.config` regardless.

### Build / CI

- [ ] **B21. Makefile builds can be stale.** `build` depends only on `*.go`/`go.mod`, so `make build VERSION=x` after a build is "up to date", and editing the embedded `examples/config.yml` doesn't rebuild. `Makefile:47`. Fix: see S7.
- [ ] **B22. CI never runs tests on branches.** The Docker image is published untested. `paths-ignore: examples/**` skips the image rebuild even though the example is embedded. `.github/workflows/*.yml`.
- [ ] **B23. No `.dockerignore`.** `COPY . .` ships the local `mangathr/` library, sqlite, `bin/` and `.git` into the build context.

## Improvements

- [ ] **I1. Mark chapters seen as each one succeeds.** Use `context.WithoutCancel` plus a timeout for the DB write and `Hooks.Flush` on shutdown. Fixes B1 and makes k8s eviction safe.
- [ ] **I2. Prevent overlapping runs.** Use a Postgres advisory lock or a SQLite lock file, or document `concurrencyPolicy: Forbid`. Warn at `track` when the folder is already used by another manga.
- [ ] **I3. Make the Discord aggregate fit.** Drop items with 0 new and no error, and truncate to 4096 characters with "…and N more".
- [ ] **I4. Stop loading every chapter of every manga per run.** `Store.List` eager-loads every chapter row (`store.go:139`). Load them per manga in `updateOne`, and drop `WithChapters` from `Find`.
- [ ] **I5. Use or drop the per-manga `Lookup` in `update`.** The result is discarded (`internal/core/update.go:77`). Use it to refresh the title, or drop it and save ~1 request per manga.
- [ ] **I6. `keep: smaller` re-encodes every run.** Kept `.jpg` pages make `Wants()` true forever. Skip the swap when nothing converted, and consider recording kept pages.
- [ ] **I7. Stream output under `-j > 1`.** Use name-prefixed lines instead of buffering each manga, so k8s logs aren't silent for long stretches.
- [ ] **I8. Support `${ENV}` references in config values** (or list indexing in `Set`), so hooks can use k8s Secrets.
- [ ] **I9. Log when the config file is missing.** A mis-mounted `/config` currently looks like a healthy empty run. Log skipped `MANGATHR_*` vars at debug.
- [ ] **I10. Run both images as non-root** (distroless `nonroot`, `USER` in the jxl stage). Document `fsGroup`.
- [ ] **I11. Dependabot for `github-actions` and `docker`.**
- [ ] **I12. Document `enableServiceLinks: false`** for k8s, or fix B19.
- [ ] **I13. MangaDex:**
  - Report @Home page fetches to `api.mangadex.network/report`.
  - Recognise `mangadex.org/chapter/<uuid>` in `Search` (`mangadex.go:120`).

## Simplification / YAGNI

- [ ] **S1.** Delete the unused `httpx.Client.Header` (`httpx.go:42,80-84`).
- [ ] **S2.** `StatusError.Error` always says `GET`. Store `req.Method` (`httpx.go:29`).
- [ ] **S3.** Replace the `ui.Bar` interface and `nopBar` with progressbar's `OptionSetVisibility(false)`.
- [ ] **S4.** Dedupe the percent calculation (`core.sizeCol` / `convert.Stats.Summary`) into `Stats.Pct()`.
- [ ] **S5.** Discord: don't render `message` when `embed: true`. Reject an empty `message` with `embed: false` at load (`hook/types.go:94`).
- [ ] **S6.** Wrap the `MarkSeen` batches in one transaction (`store.go:172`).
- [ ] **S7.** Makefile:
  - Make `build` `.PHONY` and let the Go cache handle staleness.
  - Drop `-extldflags "-static"`, `info` and `GIT_COMMIT`.
  - Drop the dead `paths-ignore` on the tag-only workflow.
- [ ] **S8.** Untrack `.idea/` and gitignore it. Drop the obsolete compose `version:`.
- [ ] **S9.** Small tidy-ups:
  - `Followed` hand-rolls what `http.Get` does (`account.go:38-51`).
  - The `off` log level can be `slog.DiscardHandler`.
  - `latest()` is O(n²); use sort plus compact.
  - Move `ErrFailures` to `cmd`.
