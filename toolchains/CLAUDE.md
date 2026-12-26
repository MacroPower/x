# Shared Dagger Toolchains

Reusable Dagger toolchain modules designed to be consumed by any project
(including this repo, which dogfoods them via the root `dagger.toml`) and
referenced remotely as `github.com/MacroPower/x/toolchains/<module>@<ref>`.

## Modules

- **`security`** — Trivy scanner: `scan-source`/`scan-image` (gate scans that
  fail on findings) and `scan-source-sarif`/`scan-image-sarif` (non-gating,
  emit SARIF for GitHub Code Scanning). Every scan passes `--config=`, so a
  `trivy.yaml` in the scanned source cannot change scan options.
- **`zizmor`** — GitHub Actions workflow linter: `lint` (+check, runs zizmor
  over `.github/workflows`; `--config` is passed only when `config-path` is set,
  otherwise zizmor auto-discovers a config or uses its built-in defaults, so it
  drops into projects without a config file) and `lint-base` (the configured
  container, exposed so consumers can wrap it for benchmarks without a `go`
  dependency). `image`/`config-path`/`workflows-dir` are optional overrides.
  Mirrors `security`'s self-contained, literal-defaulting shape.
- **`goreleaser`** — Reusable GoReleaser primitives plus the cosign/syft release
  tooling they pair with (Tier A): `goreleaser-base` (a Go base + the goreleaser
  binary), `binary`/`with-goreleaser` (install the goreleaser binary onto another
  container), `check-base`, `check` (+check, validates `.goreleaser.yaml`),
  `ensure-git-repo` (worktree-aware git bootstrap),
  `verify-binary-platform` (asserts a built binary's arch matches its target,
  catching cross-compilation mismatches), and the pure tag/digest helpers
  `version-tags`/`is-prerelease`/`deduplicate-digests`/`format-digest-checksums`/
  `registry-host` (logic lives in the `release` subpackage with plain `go test`
  unit tests). The cosign and syft tooling lives here too, since the release
  pipeline drives all three together: `with-cosign`/`with-syft` install those
  binaries onto a release container (where GoReleaser's sign and sbom steps
  invoke them), and `sign-keyless` signs published image digests with Sigstore
  keyless signing (Fulcio + Rekor; signs concurrently, callers deduplicate
  digests first, and a Docker config is mounted for cosign's own registry
  requests when credentials are supplied). The cosign and syft versions are
  pinned once here; the `tests/` submodule exercises `with-cosign`/`with-syft`
  (the binaries run) and the `sign-keyless` empty-digest no-op, while real
  signing is covered through the consumer release pipelines. It is
  **independent** of the `go` toolchain — pass the consumer's Go base via the
  `base` arg so it reuses those caches. The full release pipeline (publish/sign/
  runtime images) stays in each project's `*-ci` module, which composes these
  primitives. `release-base` + `snapshot` are the planned Tier B follow-up.
- **`image`**: Publishes container images. `publish` pushes a multi-platform
  image under each tag and returns one reference for each tag. It signs the
  image with cosign keyless signing (Fulcio and Rekor) when the caller passes an
  OIDC token. It pushes and signs the first tag before it moves the others, so
  callers pass the exact version first. `version-tags` returns the tags in that
  order. `is-current` compares the source directory of an image with the
  `definition` that `publish` recorded in a label, so a pipeline can skip an
  unchanged image. `with-metadata` sets the OCI labels and annotations.
  `format-digest-checksums` returns the input of
  `actions/attest-build-provenance`. The logic of the tag and digest helpers is
  in the `release` subpackage, which has plain `go test` unit tests. The `tests/`
  submodule publishes to a local registry service. It does not cover a
  successful signature, because signing needs an OIDC token of GitHub Actions.
  `image` and `goreleaser` each pin cosign, because `image` runs the cosign
  image and `goreleaser` installs the binary. Update both pins together.
- **`bench`** — Pipeline benchmark harness. A stage is a `*dagger.Container`
  rather than a closure, which is what lets the harness be shared at all
  (containers cross module boundaries, closures do not): `with-stage`
  accumulates named stages, `run` times each one's evaluation (sequential for
  isolated timings, parallel for full-pipeline wall-clock), and `summary`
  renders the table. Consumed by `go` and every `*-ci` module, which supply the
  project-specific stages and apply cache-busting before handing the container
  over.
- **`devbox`** — Runs commands inside a project's Devbox (Nix-backed)
  environment so CI uses the same toolchain as local development: `base` (the
  devbox image with the Nix store mounted as a seeded cache volume), `install`
  (adds the project's `devbox.json` or `devbox.jsonc` + lockfile and runs
  `devbox install`, keyed on the lockfile so the package-realisation layer
  caches), `with-source` (the
  installed environment with full source overlaid, for chaining or benchmark
  wrapping), and `run` (executes an arbitrary command via `devbox run --`,
  returning stdout). The default image is built in-module on the debian base
  (ECR Public) with a pinned single-user Nix install owned by the `devbox`
  user and the pinned devbox release binary, mirroring jetify's upstream
  Dockerfile (jetify publishes the image only to Docker Hub); `image`
  overrides it with a prebuilt equivalent. The `/nix` cache volume is seeded
  from the image's own store so the bootstrap Nix install keeps working and
  realised packages persist across runs, keyed on the devbox+nix versions (or
  the override image ref) so version bumps rotate it.
  `image`/`cache-namespace` are optional overrides. Like the other
  tool wrappers it has no `+check` — the commands are project-defined.

Each module is self-contained: its own `go.mod`/`go.sum` and no relative
`include`, so it can be sourced remotely. Tests live in per-module `tests/`
submodules that run against synthetic fixtures rather than any real project
layout. Most modules read them from a `tests/testdata/fixture` directory, and
`bench` constructs its fixtures inline. Run a single module's suite with
`dagger api call -m tests all` from its directory, or `task dagger:test` from the
repo root to run every published toolchain's suite — it discovers them from the
`tests/` submodules.

## Conventions

- **API version**: the Go SDK pinned in `dagger.lock` sets the Dagger version
  that every module targets, and generation writes it to
  `internal/dagger/entrypoint/dang.toml`. A consumer must run a Dagger CLI and
  engine at that version or later.
- **Generated code is committed.** Dagger loads a module from the files that its
  `.gitattributes` marks as generated. After you change a function signature,
  run `dagger generate -y` from the repo root and commit the result.
- **Dagger API**: import the core types and constructors from
  `dagger.io/dagger/core`, and import each dependency from
  `internal/dagger/clients/<name>`. The modules do not have a global `dag`
  client.
- **Default source** is the root of the caller's workspace, which the
  constructor reads from its optional `ws` argument. Dagger fills `ws` for a
  call from the CLI and for a call from another module.
- **Ignore patterns belong to the consumer**, not in module `+ignore`
  annotations. `dagger.toml` cannot filter a default path, so a consumer that
  excludes paths sets `source` to a directory that one of its own modules
  returns. This repo sets it to `dag://#Ci.source` for `devbox`.
- **`cacheNamespace`** defaults to each module's canonical path. Consumers
  should override it to their own repo path so cache volumes do not collide
  between projects sharing an engine.
- No `go.work`: the `tests/` submodules share the Dagger-conventional
  module path `dagger/tests`, so they cannot share one workspace, and a
  `go.work` at this level would pull the non-member test dirs into workspace
  scope. Develop each module with the `dagger` CLI instead.
