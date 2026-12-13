{
  lib,
  pkgs,
  ...
}:
let
  statix-fix = pkgs.writeShellScriptBin "statix-fix" ''
    for file in "$@"; do
      ${lib.getExe pkgs.statix} fix "$file"
    done
  '';
in
{
  runtimeInputs = [
    pkgs.deadnix
    pkgs.go
    pkgs.nixfmt-rs
    pkgs.prettier
    pkgs.yamlfmt
    statix-fix
  ];

  settings.formatter = {
    gofmt = {
      command = "gofmt";
      options = [ "-w" ];
      includes = [ "*.go" ];
    };
    nixfmt = {
      command = "nixfmt";
      includes = [ "*.nix" ];
    };
    deadnix = {
      command = "deadnix";
      options = [ "--edit" ];
      includes = [ "*.nix" ];
    };
    statix = {
      command = "statix-fix";
      includes = [ "*.nix" ];
    };
    yamlfmt = {
      command = "yamlfmt";
      includes = [
        "*.yaml"
        "*.yml"
      ];
    };
    prettier = {
      command = "prettier";
      options = [ "--write" ];
      includes = [
        "*.json"
        "*.md"
      ];
    };
  };
}
