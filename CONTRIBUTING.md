# Contributing

We treat this repo as "Open Source" within Redis: anyone who clears the bar below is welcome to contribute.

## Local setup

This is a Go project. You need Go 1.25 or later.

```bash
git clone git@github.com:redis-performance/pubsub-sub-bench.git
cd pubsub-sub-bench

# Download all dependencies
go mod download
```

To build the binary:

```bash
make build
```

This produces a `pubsub-sub-bench` binary in the current directory.

## Branch naming

```
<type>/<short-description>
```

Types: `feat`, `fix`, `refactor`, `test`, `docs`, `chore`

Example: `feat/add-pipeline-mode`

## Coding standards

- Keep changes focused; one logical change per PR.
- Follow the conventions already present in the codebase (formatting, naming, error handling).
- No dead code, no commented-out blocks.

## Submitting changes

1. Fork or create a branch from `master`.
2. Make your changes with clear, atomic commits.
3. Open a pull request against `master` with a descriptive title and summary.
4. Address review comments promptly; force-push to the same branch to update.

## Testing

- All new behaviour must be covered by tests.
- Existing tests must pass: run the test suite locally before opening a PR.
- Coverage should not decrease.

Run the full test suite (downloads dependencies, checks formatting, runs tests with race detector):

```bash
make test
```

To also generate a coverage report:

```bash
make coverage
```

To check formatting only:

```bash
make checkfmt
```

Some behaviour (e.g. TLS) can only be verified against a real Redis server. Those tests are
tagged `integration` and excluded from `make test`. Run them with Docker installed:

```bash
make test-integration
```

This generates throwaway test certs, starts a dockerized TLS-only Redis, runs the
`-tags=integration` tests against it, and tears the container down afterwards.

## Review process

- At least one maintainer approval is required before merge.
- CI must be green.
- Maintainers may request changes or close PRs that do not meet the bar — this is normal and not personal.

For the named-group and topology matrix, use a local Redis build verified to
support `tls-groups` and OpenSSL with X25519MLKEM768:

```bash
REDIS_SERVER=/absolute/path/to/redis-server REQUIRE_TLS_GROUPS=1 make test-integration
```

This mode owns disposable per-test ports, processes, and CA fixtures, and does
not require Docker. See the README TLS validation section for coverage limits.
