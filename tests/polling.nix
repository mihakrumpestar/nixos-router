{ pkgs }:
let
  inherit (pkgs) lib;
  # Stand-in for the dashboard package: only generated paths are evaluated.
  package = pkgs.coreutils;
  reader = "${package}/bin/router-device";
  credentialFile = "/run/lab.login";
  pin = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
  switch = {
    inherit credentialFile;
    driver = [ "lg-swtg124as" ];
  };
  accessPoint = certPin: {
    inherit credentialFile;
    driver = [
      "nwa50ax-pro"
      certPin
    ];
  };
  command = [ "${pkgs.coreutils}/bin/true" ];
  evaluate =
    poll:
    (pkgs.nixos {
      imports = [ ../. ];
      my.router = import ./site.nix { } // {
        node = "edge-west";
        dashboard = {
          inherit package;
          domain = "router.lab.example.org";
          basicAuthFile = "/run/lab.htpasswd";
          devices.lab = {
            inherit poll;
            zone = "home";
            ip = "10.77.1.10";
          };
        };
      };
    }).config;
  services = (evaluate switch).systemd.services;
  ap = (evaluate (accessPoint pin)).systemd.services.router-poll-lab;
  external = (evaluate { inherit command; }).systemd.services.router-poll-lab;
  accepts = poll: (builtins.tryEval (evaluate poll).my.router.dashboard.devices.lab.poll).success;
in
assert lib.hasPrefix "${package}/bin/router-dashboard collect "
  services.router-dashboard.serviceConfig.ExecStart;
assert lib.hasPrefix "${package}/bin/router-dashboard serve "
  services.router-dashboard-http.serviceConfig.ExecStart;
assert lib.hasPrefix "exec ${reader} watch " services.router-poll-lab.script;
assert lib.hasSuffix " ${reader} lg-swtg124as 10.77.1.10\n" services.router-poll-lab.script;
assert lib.hasSuffix " ${reader} nwa50ax-pro ${pin} 10.77.1.10\n" ap.script;
assert services.router-poll-lab.serviceConfig.LoadCredential == [ "login:${credentialFile}" ];
assert ap.serviceConfig.LoadCredential == [ "login:${credentialFile}" ];
assert lib.hasPrefix "exec ${reader} watch " external.script;
assert lib.hasSuffix " ${pkgs.coreutils}/bin/true 10.77.1.10\n" external.script;
assert external.serviceConfig.LoadCredential == [ ];
assert accepts { inherit command credentialFile; };
assert !accepts { command = [ "/usr/bin/true" ]; };
assert !accepts (switch // { inherit command; });
assert !accepts { inherit credentialFile; };
assert !accepts { inherit (switch) driver; };
assert !accepts (switch // { driver = [ "unknown" ]; });
assert !accepts (accessPoint "bad-pin");
true
