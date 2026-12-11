# mosdns vendored source

This directory is a **vendored copy** of the mosdns fork used by this project.

- Upstream: `https://github.com/IrineSistiana/mosdns`
- Upstream commit: `9cfb7ce985599c087cb7ccfb1531d0c0f4021242` (after v5.3.4, "update deps, go1.26")
- Project custom features are carried as `patches/mosdns/0001-managed-dns-custom-features.patch`
  (dynamic rule engine, query audit, dynamic upstream registry, address-family plugin,
  dynamic domain sets, dynamic forwarding/ECS/cache runtime extensions, healthcheck command,
  the `config_manager` plugin with in-process hot reload of the plugin graph while DNS
  listeners stay bound, integration tests, and the small upstream-file adjustments required by them).

## Why vendored?

The project needs custom GPL-3.0 mosdns plugins together with a recent upstream baseline.
Vendoring keeps the exact source used to build release binaries in the same repository
(GPL source availability) and keeps CI/Docker builds reproducible without an external
fork or moving submodule pointer.

## Updating to a newer upstream commit

1. Fetch upstream and check out the new commit in a scratch clone.
2. Apply `patches/mosdns/0001-managed-dns-custom-features.patch` with
   `git apply --3way`.
3. Resolve conflicts (upstream changes since `9cfb7ce` are expected to touch
   `pkg/query_context`, `pkg/server`, `plugin/executable/cache`, `plugin/executable/forward`).
4. Copy the resulting tree over `mosdns/` (excluding `.git`) and update `UPSTREAM_COMMIT`.
5. Regenerate the patch and run `make test`, `make race` and the Linux integration tests.

Do not edit `mosdns/` directly for project-only changes without also updating the patch;
otherwise the vendored tree and the patch drift apart.
