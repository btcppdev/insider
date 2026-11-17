{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.btcpp-insider;
  defaultPackage = self.packages.${pkgs.stdenv.hostPlatform.system}.insider;
  backupScript = pkgs.writeShellApplication {
    name = "btcpp-insider-backup";
    runtimeInputs = with pkgs; [
      coreutils
      gawk
      jq
      postgresql_18
      restic
      util-linux
    ];
    text = builtins.readFile ../scripts/backup-postgres.sh;
  };
in
{
  options.services.btcpp-insider = {
    enable = lib.mkEnableOption "Bitcoin++ Insider";
    package = lib.mkOption {
      type = lib.types.package;
      default = defaultPackage;
      description = "The Bitcoin++ Insider server package.";
    };
    listen = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:8890";
      description = "Private HTTP listen address behind the TLS reverse proxy.";
    };
    publicURL = lib.mkOption {
      type = lib.types.str;
      example = "https://beta.btcpp.dev";
      description = "Canonical public URL, without a trailing slash.";
    };
    bitcoinPlusPlusURL = lib.mkOption {
      type = lib.types.str;
      default = "https://btcpp.dev";
      description = "Bitcoin++ identity, billing, profile, and mailing-list origin.";
    };
    environmentFile = lib.mkOption {
      type = lib.types.path;
      description = "Root-owned 0400 file containing OAuth and integration credentials.";
    };
    mediaEnvironmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = "Terraform-generated Spaces endpoint, bucket, region, and public URL; loaded after application credentials.";
    };
    databaseURL = lib.mkOption {
      type = lib.types.str;
      default = "postgresql:///btcpp-insider?host=/run/postgresql";
      description = "PostgreSQL connection string used by Insider.";
    };
    editorialTimezone = lib.mkOption {
      type = lib.types.str;
      default = "America/Chicago";
    };
    backup = {
      enable = lib.mkEnableOption "encrypted, restore-verified off-host PostgreSQL backups";
      environmentFile = lib.mkOption {
        type = lib.types.path;
        description = "Root-owned 0400 file containing only the backup repository credentials and encryption password.";
      };
      calendar = lib.mkOption {
        type = lib.types.str;
        default = "*-*-* 00,06,12,18:30:00";
        description = "systemd OnCalendar expression for the verified database snapshot.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    users.users.btcpp-insider = {
      isSystemUser = true;
      group = "btcpp-insider";
    };
    users.groups.btcpp-insider = { };

    systemd.services.btcpp-insider = {
      description = "Bitcoin++ Insider publishing platform";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network-online.target"
        "postgresql.target"
      ];
      wants = [ "network-online.target" ];
      requires = [ "postgresql.target" ];
      environment = {
        ADDR = cfg.listen;
        BASE_URL = cfg.publicURL;
        BTCPP_BASE_URL = cfg.bitcoinPlusPlusURL;
        BTCPP_ARTICLE_PURCHASE_URL = "${cfg.bitcoinPlusPlusURL}/insider/purchase";
        BTCPP_COMMERCE_CHECKOUT_ENDPOINT = "${cfg.bitcoinPlusPlusURL}/api/internal/insider/checkouts";
        BTCPP_COMMERCE_MANAGEMENT_ENDPOINT = "${cfg.bitcoinPlusPlusURL}/api/internal/insider/subscriptions";
        # MAILER_ENDPOINT, MAILER_SECRET, MAILER_FROM and MAILER_DOMAIN come from environmentFile.
        BTCPP_PROJECTION_ENDPOINT = "${cfg.bitcoinPlusPlusURL}/api/internal/insider/subscriber-projections";
        BTCPP_TIP_ENDPOINT = "${cfg.bitcoinPlusPlusURL}/api/internal/insider/tips";
        DEMO_MODE = "false";
        EDITORIAL_TIMEZONE = cfg.editorialTimezone;
        INSIDER_DATABASE_URL = cfg.databaseURL;
      };
      serviceConfig = {
        User = "btcpp-insider";
        Group = "btcpp-insider";
        EnvironmentFile = [
          cfg.environmentFile
        ]
        ++ lib.optional (cfg.mediaEnvironmentFile != null) cfg.mediaEnvironmentFile;
        ExecStart = "${cfg.package}/bin/insider";
        Restart = "on-failure";
        RestartSec = 3;
        UMask = "0077";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictSUIDSGID = true;
      };
    };

    systemd.services.btcpp-insider-backup = lib.mkIf cfg.backup.enable {
      description = "Encrypt, upload, and restore-verify the Insider PostgreSQL database";
      after = [
        "network-online.target"
        "postgresql.target"
      ];
      wants = [ "network-online.target" ];
      requires = [ "postgresql.target" ];
      environment = {
        INSIDER_BACKUP_DATABASE_URL = cfg.databaseURL;
        INSIDER_BACKUP_HOST = config.networking.hostName;
        INSIDER_BACKUP_STATUS_FILE = "/var/lib/btcpp-insider-backup/status.json";
      };
      serviceConfig = {
        Type = "oneshot";
        User = "postgres";
        Group = "postgres";
        EnvironmentFile = cfg.backup.environmentFile;
        ExecStart = "${backupScript}/bin/btcpp-insider-backup backup";
        TimeoutStartSec = "45m";
        UMask = "0077";
        StateDirectory = "btcpp-insider-backup";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "btcpp-insider-backup";
        RuntimeDirectoryMode = "0700";
        CacheDirectory = "btcpp-insider-backup";
        CacheDirectoryMode = "0700";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictSUIDSGID = true;
      };
    };

    systemd.services.btcpp-insider-backup-verify = lib.mkIf cfg.backup.enable {
      description = "Download and restore-verify the latest Insider PostgreSQL backup";
      after = [
        "network-online.target"
        "postgresql.target"
      ];
      wants = [ "network-online.target" ];
      requires = [ "postgresql.target" ];
      environment = {
        INSIDER_BACKUP_DATABASE_URL = cfg.databaseURL;
        INSIDER_BACKUP_HOST = config.networking.hostName;
        INSIDER_BACKUP_STATUS_FILE = "/var/lib/btcpp-insider-backup/status.json";
      };
      serviceConfig = {
        Type = "oneshot";
        User = "postgres";
        Group = "postgres";
        EnvironmentFile = cfg.backup.environmentFile;
        ExecStart = "${backupScript}/bin/btcpp-insider-backup verify";
        TimeoutStartSec = "30m";
        UMask = "0077";
        StateDirectory = "btcpp-insider-backup";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "btcpp-insider-backup";
        RuntimeDirectoryMode = "0700";
        CacheDirectory = "btcpp-insider-backup";
        CacheDirectoryMode = "0700";
        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictSUIDSGID = true;
      };
    };

    systemd.timers.btcpp-insider-backup = lib.mkIf cfg.backup.enable {
      description = "Six-hourly encrypted Insider PostgreSQL backup";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = cfg.backup.calendar;
        Persistent = true;
        RandomizedDelaySec = "10m";
        Unit = "btcpp-insider-backup.service";
      };
    };
  };
}
