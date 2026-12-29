# Contributing

Issues and pull requests are welcome. For anything larger than a bug
fix, read [docs/design.md](docs/design.md) and open an issue first.

## Never a real session

This library reads private sessions. Nothing from one goes into an issue, a
test, a case, a document or a commit: no text, call, path, id or judge's reason.
Write a case afresh, with invented names and `example.com` hosts. Counts are
fine.

## Development

Go 1.26 or later is required. The local check is:

```sh
GOWORK=off GOFLAGS=-mod=readonly make check
```

It runs gofmt, `go mod tidy -diff`, vet, the dependency check, staticcheck,
govulncheck and the race tests. CI runs the same steps on Go 1.26.x and the
current stable release.

## Pull requests

- Keep the change focused.
- Add or update tests. Tests run offline, against models written in the test.
- A change to the rubric's text or to what a judge is asked changes
  `render.Version`, or the version in the strategy's name, and says in the pull
  request how the cases were judged with it.
- Note user-visible changes under *Unreleased* in `CHANGELOG.md`.

## Releases

The maintainer cuts releases: `make release VERSION=vX.Y.Z`, with the
changelog's *Unreleased* section written. It dates the section, runs `make
check`, commits, guards the tag, writes it with the section as its message, and
pushes the branch and the tag in one atomic push. A pushed tag is permanent, so
`make release-guard TAG=vX.Y.Z` is worth running first.
The same release can run on GitHub instead of here, from the Actions tab's
*Cut release* or with

```sh
gh workflow run cut-release.yml -f version=v0.1.0 -f dry_run=true
```

`dry_run` does everything, `make check` included, but publish; leave it
out to release. An optional `trailer` ends the release commit. The job
runs `make release` on `main` and publishes the GitHub release itself,
since a push made by a workflow does not start the release workflow.
