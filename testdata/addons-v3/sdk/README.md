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
  status `ok` a 204, the settings those of an admin who saved nothing. Any other request fails the case.
- A poll waits for a step with `after` or `at_ms` ahead. Any other request that comes too early fails.
- Tokens are `mat_test_<n>` by the number of the handshake, bootstraps `mab_test_<n>`; `rotate` puts the
  next one into the file.
- `revokes` on a step ends the tokens with its answer, as the panel does once an addon has agreed to
  stop: every request after it gets a 401 and serves no step.
- `error` of a call is the code the panel refuses it with, or why it is not sent: `scope`,
  `unsupported`, or `key` for a name on the key of a call the selector `event` opens.
- `silent` of an operation: a success of its call may come as a 204, which is no error.
- Once every step is served, the process gets SIGTERM a second later (or at `stop_at_ms`) and must exit
  by itself, unless `want.exit` names the refusal it gives up with.
- Times are of a clock the test drives: `at_ms`, `end_ms` and `stop_at_ms` count from the start.
- The journal must have no token, no address of the panel and no `sekret`, which is in the bodies.

A case with `manifest` is of the whole SDK and not of its runtime alone: `configure`, `settings`,
`secrets`, `kv`, `uirpc`, `uirpc-http`, `holder`, `migrate`, `status`, `grant` and `handle`. Go plays
them in `sdk/addon-go/scenario_test.go`.

- The addon has the manifest `manifests/valid/referrals.json` with the fields of `manifest` over it, and
  no pages unless the case has a handler of `ui.rpc`.
- A handler is given by the SDK's own means for its kind (the check of the settings, the pages' HTTP
  handler), and `do` says what it does with the store, the secrets, the settings and the grant.
- `updates` go through the holder's means one after the other, to the handler `update`.
- The JSON of a value or a body may be spaced otherwise than here.

The cases of `relay/` are of `mikan-addon relay` alone, which is written in Go: the players of the other
SDKs do not read them. Go plays them in `sdk/addon-go/internal/relay/scenario_test.go`.

- `http` of a handler is the request the application behind the relay gets and what it answers; the
  handlers go by the kind of the item, one entry a request, and none repeats. `down` is how it does not
  answer: `refused` for a port nobody listens on, `cut` for an end with the request in its hands.
- `calls` go to the relay without a credential and with the `Mikan-Item` of that request; `key` is an
  `Idempotency-Key` of the application itself.
