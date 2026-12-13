{
  description = "pathshare: temporary read-only download links for local files and directories";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    nixbot = {
      url = "github:Mic92/nixbot";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      nixbot,
    }:
    let
      inherit (nixpkgs) lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      treefmtFor = forAllSystems (pkgs: pkgs.treefmt.withConfig ./nix/treefmt.nix);
    in
    {
      packages = forAllSystems (pkgs: rec {
        pathshare = pkgs.callPackage ./nix/package.nix { };
        default = pathshare;
        image = pkgs.callPackage ./nix/image.nix { inherit pathshare; };
      });

      nixosModules = {
        pathshare = import ./nix/nixos-module.nix { inherit self; };
        default = self.nixosModules.pathshare;
      };

      devShells = forAllSystems (pkgs: {
        default = pkgs.callPackage ./nix/devshell.nix {
          treefmt = treefmtFor.${pkgs.stdenv.hostPlatform.system};
        };
      });

      formatter = treefmtFor;

      herculesCI = import ./nix/effects.nix {
        pkgs = nixpkgs.legacyPackages.x86_64-linux;
        inherit nixbot;
        inherit (self.packages.x86_64-linux.default) version;
      };

      checks = forAllSystems (
        pkgs:
        let
          inherit (pkgs.stdenv.hostPlatform) system;
        in
        {
          formatting = treefmtFor.${system}.check self;
          inherit (self.packages.${system}) pathshare image;

          nixos-module =
            (lib.nixosSystem {
              inherit system;
              modules = [
                self.nixosModules.default
                {
                  boot.loader.grub.enable = false;
                  fileSystems."/" = {
                    device = "none";
                    fsType = "tmpfs";
                  };
                  system.stateVersion = "25.11";
                  services.pathshare = {
                    enable = true;
                    publicUrl = "https://share.example.com";
                    allowRoots = [ "/srv/media" ];
                  };
                }
              ];
            }).config.system.build.toplevel;

          compose =
            pkgs.runCommand "compose-check"
              {
                nativeBuildInputs = [ pkgs.yq-go ];
              }
              ''
                yq -e '.services.pathshare.read_only == true' ${self.outPath}/compose.yaml > /dev/null
                yq -e '.services.pathshare.environment.PATHSHARE_PUBLIC_URL' ${self.outPath}/compose.yaml > /dev/null
                touch $out
              '';
        }
      );
    };
}
