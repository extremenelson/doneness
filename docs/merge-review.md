# Reviewing what was merged

A person merges every pull request here. Two habits keep that from becoming a
formality, and show changes that are each correct but add up to something wrong.
Decided by the owner on 2027-01-01.

- **Share:** a person reviews 1 merged pull request in 10 in depth.
- **Weekly digest:** everything merged in the week, for a person to read.
- **Producer:** `scripts/weekly-digest.sh`, run by hand.
- **Where it goes:** the terminal of whoever runs it. Nothing is scheduled,
  saved or published.

Neither adds an automated merge or approval.

## Once a week

From a clone of this repository:

```sh
sh scripts/weekly-digest.sh      # the last week that ended, Monday to Sunday, UTC
sh scripts/weekly-digest.sh 2    # the week before that
sh scripts/weekly-digest.sh 0    # the running week so far, with no picks
```

It needs git, a clone that is not shallow and an `origin` it can fetch. It lists
each merge to `main` with the lines added and removed, then names the pull
requests to review in depth. A character in a title that is not printable ASCII
shows as `?`.

1. Read the whole list as one set of changes: what do they add up to?
2. Review each picked pull request as if it were not merged yet. `gh pr view
   <n>` and `gh pr diff <n>` show it. Read every changed line and its tests.
3. File a bead for each problem you find.

## How the picks are made

One in ten of the week's pull requests, rounded up, so a week with any pull
request has at least one pick. They are the ones whose merge commit IDs sort
lowest. A commit ID is as good as random, and a week that ended gives the same
picks on every run, so running it again does not draw new ones.

The script knows a pull request by its commit subject: GitHub's
`Merge pull request #<n>`, or a squash merge's ` (#<n>)` at the end, which any
other commit with that ending is also taken for. Everything else is listed as
`no pull request` and never picked, a rebase merge or an edited merge subject
included. Read those lines too.
