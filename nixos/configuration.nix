{
  config,
  lib,
  pkgs,
  ...
}:
{
  networking.hostName = "btcpp-insider-beta";
  time.timeZone = "America/Chicago";

  # Both disko and the DigitalOcean guest profile discover /dev/vda. Keep one
  # explicit GRUB target rather than producing a mirrored configuration.
  boot.loader.grub.devices = lib.mkForce [ "/dev/vda" ];

  # The database lives on an independently protected DigitalOcean volume. A
  # missing mount makes PostgreSQL (and therefore Insider) fail closed.
  fileSystems."/var/lib/postgresql" = {
    device = "/dev/disk/by-id/scsi-0DO_Volume_btcpp-insider-beta-data";
    fsType = "ext4";
    options = [
      "nofail"
      "discard"
      "noatime"
    ];
  };

  services.openssh = {
    enable = true;
    settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
      PermitRootLogin = "prohibit-password";
    };
  };

  services.postgresql = {
    enable = true;
    package = pkgs.postgresql_18;
    enableTCPIP = false;
    ensureDatabases = [ "btcpp-insider" ];
    ensureUsers = [
      {
        name = "btcpp-insider";
        ensureDBOwnership = true;
      }
    ];
  };
  systemd.services.postgresql.unitConfig.RequiresMountsFor = [ "/var/lib/postgresql" ];

  services.btcpp-insider = {
    enable = true;
    listen = "127.0.0.1:8890";
    publicURL = "https://beta.btcpp.dev";
    environmentFile = "/var/lib/btcpp-insider-secrets/environment";
    backup = {
      enable = true;
      environmentFile = "/var/lib/btcpp-insider-secrets/backup-environment";
    };
  };

  services.nginx = {
    # October 2026 security fixes; keep the stable branch explicitly selected.
    package = pkgs.nginxStable;
    enable = true;
    recommendedProxySettings = true;
    recommendedTlsSettings = true;
    virtualHosts."beta.btcpp.dev" = {
      enableACME = true;
      forceSSL = true;
      locations."/" = {
        proxyPass = "http://127.0.0.1:8890";
        extraConfig = ''
          client_max_body_size 4m;
          proxy_connect_timeout 10s;
          proxy_read_timeout 90s;
          proxy_send_timeout 90s;
        '';
      };
    };
  };

  security.acme = {
    acceptTerms = true;
    defaults.email = "hello@btcpp.dev";
  };

  networking.firewall.allowedTCPPorts = [
    22
    80
    443
  ];

  nix = {
    settings.experimental-features = [
      "nix-command"
      "flakes"
    ];
    gc = {
      automatic = true;
      dates = "weekly";
      options = "--delete-older-than 30d";
    };
  };

  environment.systemPackages = with pkgs; [
    git
    htop
    postgresql_18
    restic
    tmux
  ];

  system.stateVersion = "26.05";
}
