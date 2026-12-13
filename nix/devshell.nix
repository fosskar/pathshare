{
  mkShell,
  go,
  gopls,
  gotools,
  treefmt,
}:
mkShell {
  packages = [
    go
    gopls
    gotools
    treefmt
  ];
  env.CGO_ENABLED = "0";
}
