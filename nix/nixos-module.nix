{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.pathshare;
in
{
  options.services.pathshare = {
    enable = lib.mkEnableOption "pathshare temporary file-sharing daemon";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "inputs.pathshare.packages.${pkgs.stdenv.hostPlatform.system}.default";
      description = "The pathshare package to run.";
    };

    listenAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:8090";
      example = "0.0.0.0:8090";
      description = "TCP listen address for the public download server.";
    };

    publicUrl = lib.mkOption {
      type = lib.types.str;
      example = "https://share.example.com";
      description = "External base URL prepended to generated /s/<token> links.";
    };

    allowRoots = lib.mkOption {
      type = lib.types.nonEmptyListOf lib.types.str;
      example = [ "/tank/media" ];
      description = "Directories from which files and subdirectories may be shared (mounted read-only in the unit).";
    };

    group = lib.mkOption {
      type = lib.types.str;
      default = "pathshare";
      description = "Group owning /run/pathshare/pathshare.sock so members can run pathshare add without sudo.";
    };

    autoPrune = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Periodically prune expired, exhausted, and revoked link records.";
      };

      dates = lib.mkOption {
        type = lib.types.str;
        default = "daily";
        description = "systemd OnCalendar schedule for pathshare-prune.timer.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    users.groups.${cfg.group} = { };

    environment.systemPackages = [ cfg.package ];

    systemd.services.pathshare = {
      description = "pathshare temporary download link server";
      after = [ "network.target" ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.RequiresMountsFor = cfg.allowRoots;
      environment = {
        PATHSHARE_LISTEN = cfg.listenAddress;
        PATHSHARE_PUBLIC_URL = cfg.publicUrl;
        PATHSHARE_ALLOW_ROOTS = lib.concatStringsSep ":" cfg.allowRoots;
        PATHSHARE_SOCKET = "/run/pathshare/pathshare.sock";
        PATHSHARE_STATE = "/var/lib/pathshare/links.json";
      };
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.package} serve";
        Restart = "on-failure";
        RestartSec = 5;

        DynamicUser = true;
        Group = cfg.group;
        RuntimeDirectory = "pathshare";
        RuntimeDirectoryMode = "0750";
        StateDirectory = "pathshare";
        StateDirectoryMode = "0750";
        BindReadOnlyPaths = cfg.allowRoots;

        UMask = "0027";
        CapabilityBoundingSet = "";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectKernelLogs = true;
        ProtectControlGroups = true;
        ProtectClock = true;
        ProtectHostname = true;
        LockPersonality = true;
        RestrictRealtime = true;
        RestrictNamespaces = true;
        RestrictSUIDSGID = true;
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        SystemCallArchitectures = "native";
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
        ];
      };
    };

    systemd.services.pathshare-prune = lib.mkIf cfg.autoPrune.enable {
      description = "Prune expired pathshare links";
      after = [ "pathshare.service" ];
      requires = [ "pathshare.service" ];
      environment.PATHSHARE_SOCKET = "/run/pathshare/pathshare.sock";
      serviceConfig = {
        Type = "oneshot";
        DynamicUser = true;
        Group = cfg.group;
        ExecStart = "${lib.getExe cfg.package} prune";
        CapabilityBoundingSet = "";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        RestrictAddressFamilies = [ "AF_UNIX" ];
        SystemCallArchitectures = "native";
        SystemCallFilter = [ "@system-service" ];
      };
    };

    systemd.timers.pathshare-prune = lib.mkIf cfg.autoPrune.enable {
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = cfg.autoPrune.dates;
        Persistent = true;
      };
    };
  };
}
