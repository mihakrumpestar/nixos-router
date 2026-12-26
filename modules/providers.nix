{
  config,
  lib,
  ...
}:
let
  ui = config.my.router.dashboard;
  reader = lib.getExe' ui.package "router-device";
  marker = "/run/router-viewers/active";
  devices = if ui == null then { } else ui.devices;
  pollers = lib.mapAttrs' (id: device: lib.nameValuePair "router-poll-${id}" device) (
    lib.filterAttrs (_: device: device.poll != null) devices
  );
in
{
  assertions = [
    {
      assertion = builtins.length (builtins.attrNames pollers) <= 32;
      message = "router: the dashboard supports at most 32 polled devices.";
    }
  ];

  # The HTTP service can signal demand but cannot select a command or target.
  # PathExists is checked again on exit, including a viewer arriving at logout.
  systemd.paths = lib.mapAttrs (_: _: {
    wantedBy = [ "multi-user.target" ];
    pathConfig.PathExists = marker;
  }) pollers;

  systemd.services = lib.mapAttrs (
    name: device:
    let
      inherit (device) ip poll;
      inherit (poll) credentialFile;
      command = if poll.driver != null then [ reader ] ++ poll.driver else poll.command;
    in
    {
      description = "Read dashboard telemetry for ${name}";
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      script = ''
        exec ${reader} watch ${marker} ${toString poll.interval} ${lib.escapeShellArgs (command ++ [ ip ])}
      '';
      serviceConfig = {
        TimeoutStopSec = "5s";
        DynamicUser = true;
        # A full DNS label plus the unit prefix may exceed the user name limit.
        User = "router-poll-${builtins.substring 0 19 (builtins.hashString "sha256" name)}";
        Group = "router-dashboard";
        RuntimeDirectory = name;
        RuntimeDirectoryMode = "0750";
        RuntimeDirectoryPreserve = true;
        UMask = "0027";
        LoadCredential = lib.optional (credentialFile != null) "login:${credentialFile}";
        StandardOutput = "null";
        StandardError = "null";
        IPAddressDeny = "any";
        IPAddressAllow = "${ip}/32";
        RestrictAddressFamilies = [ "AF_INET" ];
        CapabilityBoundingSet = "";
        NoNewPrivileges = true;
        PrivateDevices = true;
        PrivateTmp = true;
        ProtectHome = true;
        ProtectSystem = "strict";
        ProtectProc = "invisible";
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictNamespaces = true;
        InaccessiblePaths = [
          "-/run/secrets"
          "-/run/secrets.d"
          "-/run/router-dashboard"
          "-/run/traefik"
          "-/var/lib"
          "-/var/log"
          "-/etc/ssh"
        ]
        ++ lib.optional (credentialFile != null) "-${credentialFile}";
        MemoryMax = "96M";
        TasksMax = 32;
      };
    }
  ) pollers;
}
