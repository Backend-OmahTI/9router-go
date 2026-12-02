### Organisation bootstrap (env-seeded member keys) and self-service portal

Adds two operator features aimed at running the gateway as a shared team
gateway in a stateless deployment (Railway, Fly, a container platform):

- **`INFERHUB_UPSTREAM` / `MEMBER_KEYS` env provisioning.** On boot the gateway
  converges to the state declared in two environment variables, so a fresh
  volume on a redeploy comes up already wired instead of requiring a manual
  dashboard pass. `INFERHUB_UPSTREAM` registers an OpenAI-compatible upstream
  node plus one connection to it; `MEMBER_KEYS` creates one engine key per
  teammate with its own spend ceiling (USD), period, hard cutoff and model
  allowlist. Both are idempotent: an existing node/connection/key (matched by
  name) is left untouched, so a redeploy never rotates a secret a teammate is
  already using or resets a budget mid-period. Fail-soft: a malformed blob is
  logged and skipped rather than aborting the boot. Wired as an `fx.Invoke`
  after the schema and vault migration (`internal/bootstrap`, `internal/app`).

- **`GET /portal` self-service page.** A static, anonymous page where a member
  pastes their own engine key and sees remaining budget (with a usage bar), the
  per-window usage, the requests they have made per model, and the models their
  key may call. It performs no privileged read of its own â€” every number comes
  from `GET /v1/me/status` and `GET /v1/me/sessions`, authenticated with the
  pasted key, so a key only ever sees its own spend. No third-party origins; the
  key is kept in the tab's `sessionStorage` only (`internal/portal`).

Verified with unit tests (`internal/bootstrap`, `internal/portal`), a full
`go build ./...`, `go test ./internal/handlers/`, and an end-to-end smoke run:
boot with the env vars created the keys with the exact micro-dollar ceiling and
`hardCutoff=1`, the upstream node/connection persisted, `/portal` served, and a
second boot created nothing (idempotent).

- **`TES_COMBO` — one friendly name, cheapest-first.** Builds a combo (e.g.
  `tes`) from the upstream's live `/v1/models` catalog: one cheapest provider
  per model family, ordered by blended price, with strategy `cascade` so a
  request always starts at the least-expensive member and escalates on failure.
  Idempotent (an existing combo of that name is left untouched). This lets a
  teammate call `model: "tes"` instead of a long `prefix/provider/model` id.

- **Reconcile existing member keys.** `MEMBER_KEYS` now re-applies the budget and
  model allowlist to a key whose name already exists (previously such a key was
  skipped entirely). This is what lets a spec edit — e.g. adding the combo
  allowlist — reach keys an earlier boot created, without rotating the secret a
  teammate is already using. Per field: an entry that omits the budget or the
  allowlist leaves the stored value alone.

- **`CURATED_COMBOS` + `COMBO_REFRESH_MINUTES` — cheapest-first combos that track
  live prices.** Each combo's members are every provider of the listed model(s),
  ordered cheapest-first from the upstream's live catalog, with strategy
  `fallback` (try the cheapest, escalate on failure). The set is rebuilt at boot
  and then every N minutes so the cheapest choice follows price moves instead of
  freezing at boot. Idempotent: an existing combo is updated in place, not
  duplicated.
