{
  description = "Declarative IPv4 router and firewall for NixOS";

  inputs.nixpkgs.url = "https://flakehub.com/f/DeterminateSystems/nixpkgs-weekly/0.1";

  outputs =
    { nixpkgs, ... }:
    let
      pkgs = nixpkgs.legacyPackages.x86_64-linux;
    in
    {
      nixosModules.default = import ./default.nix;
      packages.x86_64-linux.router-dashboard = pkgs.callPackage ./dashboard/package.nix { };
      checks.x86_64-linux = import ./tests { inherit pkgs; };
    };
}
