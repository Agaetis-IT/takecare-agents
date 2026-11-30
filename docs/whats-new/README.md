# What's new, one file per version

Each final version from 0.6.0 on has a short "what's new" for its users, written in its release pull request (`docs/release.md`, step 2), in two files:

- `docs/whats-new/<x.y.z>.md`, in English;
- `site/src/whats-new/<x.y.z>.fr.md`, its French version, for the site's `/fr/`.

They are not the changelog: the changelog lists every change, the what's new says what changes for the people who use TakeCare Agents. A release candidate has no file of its own; its tag reads its final version's file.

## Where it goes

- The GitHub release's body starts with the English file, then the version's `CHANGELOG.md` section, the artifacts and how to verify them; GitHub's generated notes follow, sorted by the pull requests' labels (`.github/release.yml`).
- A final tag opens an announcement in the repository's Discussions, category "Announcements", with that same body.
- The site's "What's new" page (`/en/whats-new/`, `/fr/whats-new/`) and its Atom feeds (`/en/feed.xml`, `/fr/feed.xml`) are built from the files, final versions only, and published with the site at the final tag.

## The template

English, `docs/whats-new/<x.y.z>.md`:

```markdown
---
version: x.y.z
date: YYYY-MM-DD
---

## Highlights

- One to three items: what changes for the users, not a list of pull requests.

## Roles and levels

- The roles that move, with the level they reach (Apprentice, Practitioner, Expert).

## What comes next

- **Done**: what this version delivers, in the site's roadmap words.
- **Now**: what is being built.
- **Next**: what comes after it.
- **Later**: what is planned further.
```

French, `site/src/whats-new/<x.y.z>.fr.md`: the same front matter and the same number of highlights, with the headings `## Points forts`, `## Rôles et niveaux` and `## La suite`, and the labels `**Livré**`, `**Maintenant**`, `**Bientôt**` and `**Plus tard**`.

The date is the release's, the one of its `CHANGELOG.md` section. The text may use paragraphs, items (lines starting with a dash), `` `code` ``, `**bold**` and `[links](https://…)`; nothing else is rendered on the site.

## The check

`hack/whats-new-check.sh`, part of `make lint`, and run again by the release workflow on the tag, fails on:

- a release pull request (its newest `## [x.y.z]` section of `CHANGELOG.md` differs from the base's) without both files of its final version;
- a file without its counterpart in the other language, or named otherwise than `<x.y.z>.md` and `<x.y.z>.fr.md`;
- a front matter whose version is not the file's, or whose date is not `YYYY-MM-DD`;
- headings other than the three above, in that order;
- no highlight, more than three, or not the same number in both languages;
- a "What comes next" without its four labels;
- a date in a sentence that says a decision was made: a decision is not dated;
- a gain (a percentage, `x2`, `3×`) on a line that does not link its measure under `test/bench/`.

What it cannot check stays with the review: no customer's name, nothing that is not public (offers and their vocabulary included), every gain measured.
