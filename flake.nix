{
  description = "bitcoin++ Insider publishing platform";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
    flake-utils.url = "github:numtide/flake-utils";
    disko = {
      url = "github:nix-community/disko";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    nixos-anywhere = {
      url = "github:nix-community/nixos-anywhere";
      inputs.nixpkgs.follows = "nixpkgs";
      inputs.disko.follows = "disko";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      flake-utils,
      disko,
      nixos-anywhere,
    }:
    let
      insiderFor =
        pkgs:
        pkgs.buildGo127Module {
          pname = "btcpp-insider";
          version = "0.1.0";
          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [
              ./go.mod
              ./go.sum
              ./cmd
              ./internal
            ];
          };
          vendorHash = "sha256-1+Jai88VykQt5se86bCeJuW3gWz0ChP/COyfRiUJ5hE=";
          ldflags = [
            "-s"
            "-w"
          ];
          doCheck = false;
          subPackages = [
            "cmd/insider"
            "cmd/substack-import"
          ];
        };
    in
    {
      nixosModules.default = import ./nix/module.nix { inherit self; };
      nixosConfigurations.btcpp-insider-beta = nixpkgs.lib.nixosSystem {
        modules = [
          { nixpkgs.hostPlatform = "x86_64-linux"; }
          disko.nixosModules.disko
          self.nixosModules.default
          ./nixos/digitalocean.nix
          ./nixos/disk-config.nix
          ./nixos/configuration.nix
        ];
      };
    }
    // flake-utils.lib.eachDefaultSystem (
      system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
      in
      {
        formatter = pkgs.nixfmt;
        packages = {
          default = insiderFor pkgs;
          insider = insiderFor pkgs;
          nixos-anywhere = nixos-anywhere.packages.${system}.nixos-anywhere;
        };
        devShells.default = pkgs.mkShell {
          packages = with pkgs; [
            go_1_27
            gopls
            gotools
            doctl
            git
            just
            nixfmt
            nodejs_24
            openssl
            opentofu
            postgresql_18
            ripgrep
            nixos-rebuild
            nixos-anywhere.packages.${system}.nixos-anywhere
          ];
        };
      }
    );
}
