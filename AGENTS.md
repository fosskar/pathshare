# pathshare

## verification

```bash
nix develop -c go test ./...
nix fmt
nix build --no-link -L .#checks.x86_64-linux.{pathshare,image,formatting,compose,nixos-module}
```

- `go` is provided by `devShells.default`, not the host `PATH`.
- Skip `nix flake check` on `x86_64-linux` hosts with `aarch64-linux` `binfmt` enabled, because `checks` spans both architectures and compiles the `aarch64-linux` Go and NixOS test closures under QEMU.

## rules & invariants

- Keep the public TCP listener read-only (`/healthz` and `/s/{token}*` only). Admin endpoints (`/api/links`, `/api/prune`) must bind exclusively to the local Unix socket, never TCP.
- Validate paths through `paths.ResolveAllowed` both on link creation and on every download or directory walk so symlinks created later cannot escape `allowRoots`.
- Keep `CGO_ENABLED = "0"` with zero C or external database dependencies. `internal/store` persists state via temp-file `fsync` and atomic `rename` JSON, keeping `PasswordHash` on `diskRecord` only and `json:"-"` on `store.Link` so admin API responses never expose password hashes.
- Limit flake inputs to `nixpkgs` and `nixbot` (skip `flake-parts` and `treefmt-nix`), and keep Nix evaluation IFD-free (`nixbot` evaluates with `iets eval-jobs`).
- `nix/package.nix` filters `src` through `lib.fileset.toSource` (`go.mod`, `go.sum`, `main.go`, `internal`). Add any new top-level Go path there or Nix sandbox builds will miss it, and update `vendorHash` whenever `go.mod` or `go.sum` changes.
- `nix/image.nix` uses `dockerTools.streamLayeredImage` (executing `./result` streams a docker archive to stdout) with `Entrypoint` pointing to `lib.getExe pathshare`, `Cmd = [ "serve" ]`, and `PATH` in `config.Env`. Do not add `pathshare` to `contents`.

## releases

Bump `version` in both `nix/package.nix` and `compose.yaml` (`PATHSHARE_TAG` default). After `nixbot` builds `main` green, `nix/effects.nix` creates tag `v<version>`, which triggers `.github/workflows/release.yml` to publish multi-arch OCI manifests (`:<version>`, `:v<version>`, `:latest`) to `ghcr.io/fosskar/pathshare` and attach static Linux tarballs to the GitHub Release.
