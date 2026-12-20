{
  pkgs,
  nixbot,
  version,
}:
let
  inherit (nixbot.lib.effects { inherit pkgs; }) mkEffect;
in
{ primaryRepo, ... }:
{
  # push effects run only after all checks pass on main; tag push starts .github/workflows/release.yml
  onPush.default.outputs.effects = pkgs.lib.optionalAttrs (primaryRepo.branch or null == "main") {
    release-tag = mkEffect {
      name = "effect-release-tag";
      inputs = [ pkgs.gh ];
      secretsMap.git.type = "GitToken";
      effectScript = ''
        GH_TOKEN=$(readSecretString git .token)
        export GH_TOKEN
        if response=$(gh api repos/fosskar/pathshare/git/ref/tags/v${version} 2>&1); then
          echo "v${version} exists"
        elif [[ $response == *"HTTP 404"* ]]; then
          gh api repos/fosskar/pathshare/git/refs -f ref=refs/tags/v${version} -f sha=${primaryRepo.rev}
        else
          echo "$response" >&2
          exit 1
        fi
      '';
    };
  };

  onSchedule.update-flake-inputs = {
    when = {
      dayOfWeek = [ "Wed" ];
      hour = 11;
      minute = 0;
    };
    outputs.effects.update-flake-inputs = mkEffect {
      name = "effect-update-flake-inputs";
      checkout = true;
      inputs = [ pkgs.nix ];
      secretsMap.git.type = "GitToken";
      effectScript = ''
        nix --extra-experimental-features 'nix-command flakes' \
          run github:fosskar/nixfiles#updater-effect -- flake-inputs
      '';
    };
  };
}
