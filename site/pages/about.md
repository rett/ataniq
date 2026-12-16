---
title: About these docs
description: The licence, the status of Ataniq, what these pages cover, how they are checked, which release they describe and how to report a problem.
doctype: explanation
---
## 1. Licence

Ataniq is released under the MIT licence. The text is in the `LICENSE` file of the [repository](https://github.com/rett/ataniq). The licence covers the software and its documentation, including these pages.

## 2. Status

Ataniq is a developer foundation, and most of its function is unqualified. The [home page](/) gives a short form of the maturity table. The repository's README is the authority for it. These pages do not claim a capability that the README or the repository's guides do not state.

## 3. What is here and what is not

- The pages written by hand are an overview of the design, the safety model, the build and check workflow, the terminal console and federation.
- The [releases](/releases/) page is generated from `CHANGELOG.md` of the repository.
- There is no command reference yet. The guides in the repository's `docs/` folder and each command's own help are the detail until there is one.
- The repository also holds owner-only runbooks and the kits and manuals for attended qualification sittings. These pages do not summarize them.

When these pages and the repository's guides disagree, the code and its guides are right. Report the difference.

## 4. How the pages are checked

The pages are written by hand and checked before they are published. The checks cover form, not truth:

- each page has front matter with a title and a description (the build warns when a description is not 120 to 155 characters, and refuses a document type it does not know);
- no two pages have the same title;
- each link to another page or file of the site resolves;
- no page contains a word from the site's list of forbidden strings, such as private paths, addresses and key markers.

By convention, each page except the home page ends with a See also list. No check enforces it.

The site's build also checks the generated output. No check runs a command shown on a page, and no check establishes that a page is accurate or complete. A careful reader still has to compare a page with the repository. Read the guide in the repository before you rely on a detail.

The pages use placeholders in capitals, such as `DIR`, `PROJECT` and `FILE`, for a value you supply.

## 5. Which release a page describes

The site's configuration names the release the pages describe. The hand-written pages cover both release builds and explicitly marked development trials. The dev launch trial is confined to the scratch machine. The releases page is generated from `CHANGELOG.md` at that release's tag and lists released versions only. If the release has no tag yet, the build uses `develop` instead, and the footer of each page says "unreleased". If you run a different release of Ataniq, check the [releases](/releases/) page for what changed since the release these pages describe.

## 6. Report a problem

Open an issue at [github.com/rett/ataniq/issues](https://github.com/rett/ataniq/issues). Say which page, what you read, what you expected and what happened. Do not paste tokens, credentials or private paths.

## See also

- [Home](/)
- [Architecture](/architecture/)
- [Safety](/safety/)
- [Build and check](/build-and-check/)
- [Releases](/releases/)
