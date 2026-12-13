{
  lib,
  buildGoModule,
}:
buildGoModule {
  pname = "pathshare";
  # single source of truth for releases; nix/effects.nix and release.yml read it
  version = "0.1.2";

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../main.go
      ../internal
    ];
  };

  vendorHash = "sha256-xiXCSo6QynTrqwO4VY7wl8+88wwFZUcxPKwaTwxE+wA=";

  ldflags = [
    "-s"
    "-w"
  ];

  env.CGO_ENABLED = "0";

  meta = {
    description = "Temporary read-only download links for local files and directories";
    homepage = "https://github.com/fosskar/pathshare";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
    mainProgram = "pathshare";
  };
}
