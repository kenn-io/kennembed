# Documentation

Follow [Kit’s documentation profile](https://github.com/kenn-io/kit/blob/main/docs/adopting-docs.md).

Ordinary Markdown pages need OKF frontmatter with `type` (Guide, Reference
or Explanation), `title`, `description` and `generated`. Record the actual
author in `generated.by` (`tool/model`, `human:id` or `process:id`) and advance
`generated.at` to the UTC edit time for meaningful changes. Rewrapping alone
doesn't need a new timestamp.

Skip README, AGENTS, CLAUDE, skill bundles, changelogs, release notes
(including `release-notes/` and `docs/releases/`), `.github`, `testdata`,
`vendor` and `node_modules`. Frontmatter is optional on `index.md` and
forbidden on `log.md`.

Run `prek install` once for the staged Markdown check. Before a PR, stage new
pages with `git add` so the checker sees them, then run
`git fetch origin main && make check-frontmatter BASE_REF=origin/main`.
