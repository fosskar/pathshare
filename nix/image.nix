{
  lib,
  dockerTools,
  pathshare,
}:
let
  nss = dockerTools.fakeNss.override {
    extraPasswdLines = [ "pathshare:x:1000:1000::/var/lib/pathshare:/sbin/nologin" ];
    extraGroupLines = [ "pathshare:x:1000:" ];
  };
in
dockerTools.streamLayeredImage {
  name = "ghcr.io/fosskar/pathshare";
  tag = pathshare.version;

  contents = [
    dockerTools.caCertificates
    nss
  ];

  extraCommands = ''
    mkdir -m 1777 tmp
    mkdir -p -m 0750 var/lib/pathshare run/pathshare
  '';

  uid = 1000;
  gid = 1000;
  uname = "pathshare";
  gname = "pathshare";

  config = {
    Entrypoint = [ (lib.getExe pathshare) ];
    Cmd = [ "serve" ];
    User = "1000:1000";
    ExposedPorts = {
      "8090/tcp" = { };
    };
    Env = [
      "PATH=${lib.makeBinPath [ pathshare ]}"
      "TMPDIR=/tmp"
    ];
    Labels = {
      "org.opencontainers.image.title" = "pathshare";
      "org.opencontainers.image.description" = pathshare.meta.description;
      "org.opencontainers.image.source" = pathshare.meta.homepage;
      "org.opencontainers.image.version" = pathshare.version;
      "org.opencontainers.image.licenses" = "MIT";
    };
  };
}
