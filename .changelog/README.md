# Changelog fragments

Don't add entries to `CHANGELOG.md` in a pull request. Add your entry here as
its own file, and the release step folds every file into the new release
section, in merge order, and deletes them. Separate files mean pull requests
never conflict over the changelog. The first release writes `CHANGELOG.md`; to
fix an entry that already shipped, edit it directly.

Name the file anything unique, ending in `.txt`: the branch slug
(`device-code-timeout.txt`) or the pull request number (`123.txt`). Write one
fenced block per entry:

````text
```release-note:fixed
`passbroker end` restores a token file that was missing before the session.
```
````

The kind after `release-note:` is a Keep a Changelog section: `added`,
`changed`, `deprecated`, `removed`, `fixed`, or `security`. One file can hold
several blocks of different kinds. Write the entry as it should read in the
changelog; the release step adds the leading `- `.

A pull request with no user-visible change needs no fragment.
`make release-check`, which CI runs, validates the files, and
`python3 scripts/changelog.py preview` shows the next release's section.

This README keeps the directory in git between releases; leave it in place.
