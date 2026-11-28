# Ataniq documentation site (detached branch)

This branch holds the hand-written pages of the Ataniq documentation site and its configuration. It shares no history with `develop` or `master`.

**Never merge this branch into a code branch, and never merge a code branch into it.** Changes here are made on `agent/*` branches cut from this one and brought in with the lead's approval. Nothing built is committed: the site is generated at publish time.

## What is here

| Path | What it holds |
|---|---|
| `site/pages/*.md` | the hand pages: Markdown with `title` and `description` front matter (description 120 to 155 characters), numbered `##` headings, a "See also" list at the end |
| `site/site.json` | the site address, the release the pages describe, the menu order, the forbidden words |
| `site/static/` | files copied to the site root unchanged (see its README) |
| `.github/workflows/pages.yml` | check and build on pull requests; check, build and deploy on a push to this branch |
| `tools/build-local.sh` | the same steps on your machine |

The generator is Qargi's (`lib/site.py`), taken from the Qargi repository at the tag pinned in the workflow and in `tools/build-local.sh`, with its commit SHA checked. The releases page is generated from Ataniq's `CHANGELOG.md` at the release named by `release` in `site/site.json`; when that release has no tag yet, the build uses `develop` and the pages say "unreleased". Ataniq has no generated command reference (`"reference": false`).

## Build it locally

You need `git` and `python3` 3.11 or later, a checkout of the Ataniq repository and a checkout of the Qargi repository.

```sh
git clone --branch gh-pages https://github.com/rett/ataniq.git ataniq-site
git clone https://github.com/rett/ataniq.git ataniq-main
git clone https://github.com/rett/qargi.git qargi-main
cd ataniq-site
tools/build-local.sh ../ataniq-main ../qargi-main ../ataniq-site-out
python3 -m http.server --directory ../ataniq-site-out 8000
```

The script only reads the two repositories and writes only to the output directory and a temporary one. Set `ATANIQ_REF` to build Ataniq's sources from another ref.

## Update the pages after a release

1. Set `release` in `site/site.json` to the new version (`qargi release site VERSION` does this at a release).
2. Run `tools/build-local.sh` and fix what the checks report.
3. Commit on an `agent/*` branch cut from this branch and bring it in with the lead's approval.

## Publishing

Pushes to this branch deploy through GitHub Actions. The repository owner sets Settings > Pages > Source to GitHub Actions once, lets the `github-pages` environment deploy from `gh-pages`, and sets the custom domain with its DNS record. The workflow pins Actions to full commit SHAs and records their version tags in comments.
