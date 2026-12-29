# Backlog

What's left after the 2026-12-29 review. The fixed items were merged into v3 from the `fix/*` branches.

## Open

- [ ] **Run both images as non-root.** Use distroless `nonroot` and set `USER` in the jxl stage. Existing volumes need `fsGroup` or a one-off `chown`; document that.
- [ ] **Cubari imgchest `<Web>` link may be wrong.** `https://imgchest.com/<slug>` vs `/p/<slug>`. Not confirmed against the site. `internal/source/cubari/cubari.go:38`.
- [ ] **`convert --rename` uses only the global `download.template`.** It ignores per-source `template` overrides. Fixing this needs the folder's source, which means a DB lookup by folder name.
- [ ] **`keep: smaller` re-encodes kept pages on every run.** The swap is skipped now, but the work isn't. Record kept pages, in ComicInfo or a sidecar.
- [ ] **Manga removed upstream may show "0 new" forever.** `update` no longer calls `Lookup`, so this depends on whether the source's chapter feed errors. Check MangaDex's response for a deleted title.
- [ ] **k8s service link `mangathr-database-postgres` still breaks loading.** It injects `MANGATHR_DATABASE_POSTGRES_PORT=tcp://…`, which is a real key path. This is documented: use `enableServiceLinks: false`.

## Nits

- **`-j` output prefixes:** titles that share their first 23 columns get the same prefix. `failLine`'s two lines can interleave with another manga's output.
- **`track` on an already-tracked manga:** it warns about its own directory, then fails "already tracked" only after the confirm prompt. Check before prompting.
- **`Store.SeenCounts`:** the raw SQL hard-codes `chapters` / `manga_chapters`. Use the ent constants.
- **CI runs tests twice:** pushes to main/v3 trigger both test.yml and docker-publish's `workflow_call`, and same-repo PRs run on both push and PR.
- **MangaDex@Home reports:** redirect hops are reported as failures, and reports still in flight at exit are dropped.
- **`download.Tagged`:** a trailing ` [..]` that is itself over the 200-byte cap still lets `Clean` cut the `(jxl)` block.
- **`convert --dry-run` message order:** "would restore X from .old" is followed by "no chapters found" when X is the only chapter.
- **"left N loose image(s)" lines fire too often:**
  - A cover beside volume folders that hold cbz files prints one line per series.
  - A parent folder is reported too, along with its child.
- **`config show` masks by value:** any field equal to an expanded `${VAR}` value is masked too.
- **`${VAR}` in a one-line flow mapping** (`{port: ${P}}`) is invalid YAML. Use block style.
- **Missing-config warning:** env-only setups in the image see "config file not found" on every run, because the image sets `MANGATHR_CONFIG`.
