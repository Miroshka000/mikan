# Scenarios of the SDK runtime

What an SDK sends to the panel and what it does with the answers, once for the Go, TypeScript and
Python SDKs. Each language plays them with a small server of its own (Go: `sdk/addon-go/internal/sdktest`
and `internal/runner/scenario_test.go`). They are test data of this repository, not an emulator for
authors of addons.

A file is `{"cases": [...]}`. The fields of a case are documented in `sdktest/scenario.go`. In short:

- `handlers` say what the author's handler of each kind does, one entry a call, the last one repeats.
- `steps` are the requests that must come. A request takes the first step left that it matches: the
  method, the path, the `headers` named (null: absent, `x*`: a prefix) and the fields of `body` named.
- A request that matches no step gets the answer of a panel with nothing to say: a handshake its
  session (with `session` of the case over it), a poll `{"items": []}` once its `wait_ms` is over, the
  status `ok` a 204. Any other request fails the case.
- A poll waits for a step with `after` or `at_ms` ahead. Any other request that comes too early fails.
- Tokens are `mat_test_<n>` by the number of the handshake, bootstraps `mab_test_<n>`; `rotate` puts the
  next one into the file.
- `revokes` on a step ends the tokens with its answer, as the panel does once an addon has agreed to
  stop: every request after it gets a 401 and serves no step.
- `error` of a call is the code the panel refuses it with, or why it is not sent: `scope`,
  `unsupported`, or `key` for a name on the key of a call the selector `event` opens.
- Once every step is served, the process gets SIGTERM a second later (or at `stop_at_ms`) and must exit
  by itself, unless `want.exit` names the refusal it gives up with.
- Times are of a clock the test drives: `at_ms`, `end_ms` and `stop_at_ms` count from the start.
- The journal must have no token, no address of the panel and no `sekret`, which is in the bodies.
