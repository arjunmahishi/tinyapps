# tinyapps contributor guidelines

## Go testing standards

- Default to black-box integration tests. Run the built Go executable on
loopback with a disposable `TINYAPPS_HOME`. Exercise real HTTP, files, SQLite
databases, and blobs. Assert user-visible behavior and persisted state, not
implementation details.
- Keep integration tests cheap to add. Put Go executable tests in
`testharness/` and reuse its helpers for startup, readiness, shutdown, and
HTTP. Put fixture setup and disk inspection helpers there when needed. Tests
should declare setup, requests, and expected outcomes, with no hard-coded
ports, real home directories, shared data, fixed sleeps for readiness, or
manual cleanup. For browser SDK flows, use a real browser with the same
loopback and disposable-home setup.
- Reserve unit tests for critical logic that can make or break the service and
is impractical to cover through the executable: name and path validation,
single-statement SQL enforcement, and per-connection `ATTACH`/`DETACH` denial.
Keep those cases focused. Cover config, startup failures, routes, headers, SQL
bindings and results, WAL behavior, and blobs through integration tests.
- Test the Go implementation against its intended behavior as a greenfield
project. Do not run, import, or compare against the Python implementation as a
test oracle or fixture. Leave the existing Python tests intact for rollback.
- Each slice adds or extends integration coverage for the behavior it
introduces. Run the relevant focused tests before handing off for review.

## Commit messages

- Use an imperative `<subsystem>: <summary>` subject. Aim for 50 characters
  and keep it within 72. Omit the trailing period.
- If a body is needed, separate it from the subject with a blank line and
  hard-wrap prose at 72 columns. Leave URLs and other unbreakable text intact.
- State what changed and why. Include context or trade-offs that aren't
  obvious from the diff. Omit test results and session narration.
