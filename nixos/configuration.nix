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
    mediaEnvironmentFile = "/var/lib/btcpp-insider-secrets/media-environment";
    backup = {
      enable = true;
      environmentFile = "/var/lib/btcpp-insider-secrets/backup-environment";
    };
  };

  # The shared mailer is reachable through its existing SSH gateway. Keep the
  # authenticated HTTP transport on loopback and encrypt the network hop.
  programs.ssh.knownHosts.insider-mailer = {
    hostNames = [ "45.55.129.100" ];
    publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFr8aa8zxjV5lL23wR6j9/lLqPT3VjNEWYIUmN/detiF";
  };
  systemd.services.btcpp-insider-mailer-tunnel = {
    description = "Encrypted connection to the shared bitcoin++ mailer";
    wantedBy = [ "multi-user.target" ];
    after = [ "network-online.target" ];
    wants = [ "network-online.target" ];
    serviceConfig = {
      DynamicUser = true;
      LoadCredential = "ssh-key:/var/lib/btcpp-insider-secrets/mailer-tunnel-key";
      ExecStart = "${pkgs.openssh}/bin/ssh -NT -i %d/ssh-key -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/etc/ssh/ssh_known_hosts -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -o ServerAliveCountMax=3 -L 127.0.0.1:8889:127.0.0.1:9998 root@45.55.129.100";
      Restart = "always";
      RestartSec = 5;
      UMask = "0077";
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectSystem = "strict";
      ProtectHome = true;
    };
  };
  systemd.services.btcpp-insider = {
    after = [ "btcpp-insider-mailer-tunnel.service" ];
    wants = [ "btcpp-insider-mailer-tunnel.service" ];
    # Only recurring checkout currently uses shared Stripe Tax calculation.
    environment.INSIDER_LEGACY_CHECKOUT_DISABLED = "true";
    # https://www.youtube.com/@btc_insider — verified from its channel metadata.
    environment.INSIDER_YOUTUBE_CHANNEL_ID = "UCF4YS7LRclskSykUg8AwowA";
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
