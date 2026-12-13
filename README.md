# pathshare

`pathshare` is a read-only HTTP server and CLI that generates temporary download links for files and directories already on local disk. Upload-based sharing services such as MicroBin, Pingvin Share, Gokapi, and Send require uploading a second copy of every shared file. `pathshare` streams files straight from configured root directories (`http.ServeContent` with resumable HTTP `Range` requests) and streams shared folders on the fly as uncompressed `.zip` archives (`zip.Store`) with no temporary files or extra storage.

## Usage

```bash
pathshare add /tank/media/movies/example.mkv --ttl 24h --max-downloads 3
pathshare add /tank/media/books/audiobooks/dune --ttl 7d --password --note "brother"
pathshare list
pathshare revoke <token-or-prefix>
pathshare prune
```

Example `pathshare list` output:

```text
TOKEN                   EXPIRES  DL   PASS  PATH                                NOTE
k8Qp3vN2mR9xL4wZ1tY6aA  6d23h    0    yes   /tank/media/books/audiobooks/dune/  brother
m2Xz9bC4vN7qW1eR5tY8uI  23h58m   1/3  -     /tank/media/movies/example.mkv
```

Opening `https://share.example.com/s/<token>` in a browser shows a dark-mode download page with the filename, size, remaining time, and remaining downloads (or a password prompt when `--password` was used). For shared directories, recipients can fetch individual files or download the whole folder as a streamed `.zip`. Command-line clients can download directly with `curl -fLO https://share.example.com/s/<token>/download` (plus `-u :password` for password-protected links).

## NixOS

Targets `nixos-unstable` (`x86_64-linux` and `aarch64-linux`). Flake outputs:

- `packages.<system>.default` (`packages.<system>.pathshare`): static `CGO_ENABLED=0` Go binary.
- `packages.<system>.image`: distroless `dockerTools.streamLayeredImage` archive stream.
- `nixosModules.default` (`nixosModules.pathshare`): `services.pathshare`.

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    pathshare = {
      url = "github:fosskar/pathshare";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { nixpkgs, pathshare, ... }: {
    nixosConfigurations.host = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        pathshare.nixosModules.default
        {
          services.pathshare = {
            enable = true;
            listenAddress = "127.0.0.1:8090";
            publicUrl = "https://share.example.com";
            allowRoots = [ "/tank/media" ];
          };
          users.users.alice.extraGroups = [ "pathshare" ];
        }
      ];
    };
  };
}
```

`services.pathshare` mounts `allowRoots` read-only inside the unit's mount namespace (`BindReadOnlyPaths`) and installs the `pathshare` CLI in `environment.systemPackages`. Group `0660` permissions on `/run/pathshare/pathshare.sock` grant CLI access to members of `services.pathshare.group`, and `pathshare-prune.timer` cleans up expired records daily (`autoPrune.enable = true`). Point any reverse proxy (Caddy, Nginx, Traefik, or `netbird-proxy`) at `listenAddress`.

## Docker Compose

Multi-architecture OCI images (`amd64` and `arm64`) are published to `ghcr.io/fosskar/pathshare`. Using [`compose.yaml`](compose.yaml):

```bash
PATHSHARE_PUBLIC_URL=https://share.example.com PATHSHARE_MEDIA_DIR=/tank/media docker compose up -d
docker compose exec pathshare pathshare add /data/movies/example.mkv --ttl 24h
```

## Design and security model

- Separated public and admin surfaces: the TCP HTTP listener serves only `GET /healthz`, `GET/POST /s/{token}`, `GET/HEAD /s/{token}/download`, and `GET/HEAD /s/{token}/file/{relpath...}`. Uploads, directory browsing outside active 128-bit tokens, and web administration are absent from the TCP listener. Link creation, listing, revocation, and pruning listen exclusively on the local Unix socket (`/run/pathshare/pathshare.sock`).
- Symlink containment on creation and access: `allowRoots` and target paths are resolved with `filepath.EvalSymlinks` when `pathshare add` runs and again on every HTTP download or directory walk, blocking symlinks added after link creation that point outside `allowRoots`. Only regular files and directories are served.
- Range-aware download counting: `HEAD` requests, preview page loads, and mid-stream HTTP `Range` requests (byte offset > 0) do not increment `downloads`, so video scrubbing and interrupted transfers do not burn `--max-downloads`. Each individual file fetched from a shared directory counts as one download against `--max-downloads`.
- Atomic state without CGO: link records and `bcrypt` password hashes are stored in `/var/lib/pathshare/links.json` (`0600`) via temp-file `fsync` and atomic `rename`. Restarting the daemon rotates the HMAC key kept in memory for auth cookies, requiring unlocked browser sessions to re-enter the link password while preserving links and counters.

## Configuration

Flags and matching environment variables for `pathshare serve`:

| Flag           | Environment variable    | Default                         | Description                                                        |
| -------------- | ----------------------- | ------------------------------- | ------------------------------------------------------------------ |
| `--listen`     | `PATHSHARE_LISTEN`      | `0.0.0.0:8090`                  | TCP listen address for the public HTTP server.                     |
| `--public-url` | `PATHSHARE_PUBLIC_URL`  | none (required)                 | External base URL used when printing `/s/<token>` links.           |
| `--allow-root` | `PATHSHARE_ALLOW_ROOTS` | none (required)                 | Allowed root directory (repeatable flag or `:`-separated env var). |
| `--socket`     | `PATHSHARE_SOCKET`      | `/run/pathshare/pathshare.sock` | Admin Unix socket path (also read by CLI subcommands).             |
| `--state`      | `PATHSHARE_STATE`       | `/var/lib/pathshare/links.json` | Path to the JSON link store.                                       |

NixOS options under `services.pathshare`: `enable`, `package`, `listenAddress` (`"127.0.0.1:8090"`), `publicUrl`, `allowRoots`, `group` (`"pathshare"`), `autoPrune.enable` (`true`), and `autoPrune.dates` (`"daily"`).

## License

[MIT](LICENSE)
