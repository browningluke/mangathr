# 📦 Mangathr Legacy

[![npm version](https://badge.fury.io/js/mangathr-legacy.svg)](https://badge.fury.io/js/mangathr-legacy)
[![Known Vulnerabilities](https://snyk.io/test/github/browningluke/mangathr-legacy/badge.svg)](https://snyk.io/test/github/browningluke/mangathr)


**mangathr-legacy** is a command-line program to download manga chapters from numerous online platforms (See [Plugins](#plugins)). It supports monitoring ongoing manga to check for new chapters. It bundles each chapters with an accompanying ComicInfo.xml for correct numbering in manga readers such as [Komga](https://github.com/gotson/komga).

<p align="center"><img src=".github/readme_images/demo.gif" /></p>

## ⚠️ Legacy branch

This branch (`v0`) is legacy and deprecated, and will not receive any further updates. It has been superseded by [mangathr](https://github.com/browningluke/mangathr), a faster rewrite in Go with more features.

## Features

- Supports downloading and monitoring 7+ different sites.
- Automatically includes `ComicInfo.xml` for use with manga readers.
- Rename and renumber chapters from within the download interface.
- Support for bulk chapter renaming with Regex.

## Installation
    npm install -g mangathr-legacy

### Build from source

Ensure you have `npm` and `node` installed and run the following commands:

    $ git clone -b v0 https://github.com/browningluke/mangathr.git && cd mangathr
    $ npm install
    $ npm run build
    $ npm link


## Usage

    $ mangathr-legacy [SUBCOMMAND] [OPTIONS]

When downloading chapters (download or update), chapters will be downloaded into subfolder in current working directory.


### Subcommands

    download <plugin> <query>           Download chapter(s) of a manga
                                        from plugin.
    register <plugin> <query>           Register manga to database for
                                        new chapter checking.
    manage   <delete || list>           Manage the manga currently
                                        registered in the database.
    update                              Check registered manga for new
                                        chapters.


### Options

    -h, --help                          Displays this help text and
                                        exits.
    -y                                  Register manga or download all
                                        chapters without need for user
                                        confirmation.
    --list-plugins                      Prints all available plugins.


## Plugins

- Mangadex
- Cubari
- Guya Reader
- CatManga
- Webtoons
- Mangakakalot
- Mangasushi


### Mangadex

Accepts any search query and returns the closest match. Also accepts Mangdex `title` or `chapter` URLs as query; as well as a `title` ID.

E.g.
- `mangadex.org/title/TITLE_ID`
- `mangadex.org/chapter/CHAPTER_ID`
- `TITLE_ID`

### Cubari

Accepts Imgur, Gist and Mangdex cubari URLs.

E.g.
- `cubari.moe/read/imgur/ID`
- `cubari.moe/read/gist/ID`
- `cubari.moe/read/mangadex/ID`

### Guya Reader

Accepts any site hosting a Guya reader.

E.g
- `guya.moe/read/manga/ID`
- `danke.moe/read/manga/ID`
- `hachirumi.com/read/manga/ID`

### CatManga, Webtoons, Mangakakalot, Mangasushi

Accepts any search term and returns the closest match.

## Branch status

| Version | Branch | Status | Deprecated | Maintenance |
|---|---|---|---|---|
| v3 | [`v3`](https://github.com/browningluke/mangathr/tree/v3) | **Active** | - | New features, bug fixes and security updates |
| v2 | [`v2`](https://github.com/browningluke/mangathr/tree/v2) | Maintenance | 2026-05-24 | Security updates only, no new features |
| v1 | [`v1`](https://github.com/browningluke/mangathr/tree/v1) | Deprecated | 2023-04-07 | None, upgrade to v3 |
| v0 (TypeScript) | [`v0`](https://github.com/browningluke/mangathr/tree/v0) | Deprecated | 2024-07-25 | None, upgrade to v3 |

`v0` and `v1` stay available, but will not receive any further updates.
