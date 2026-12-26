{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  r = config.my.router;
  iface = types.strMatching "[a-zA-Z][a-zA-Z0-9._-]{0,14}";
  octet = "(0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])";
  ipPattern = "${octet}([.]${octet}){3}";
  ip = types.strMatching ipPattern;
  name = types.strMatching "[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?";
  label = "[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?";
  domain = "${label}([.]${label})+";
  mac = types.strMatching "([0-9a-f]{2}:){5}[0-9a-f]{2}";
  unicastMac = types.strMatching "[0-9a-f][02468ace](:[0-9a-f]{2}){5}";
  required = type: mkOption { inherit type; };
  defaulted = type: default: mkOption { inherit type default; };
  transport = types.enum [
    "tcp"
    "udp"
  ];
  forwardPort = types.ints.between 1 65535;
  nodes = types.attrsOf ip;
  suffix = types.strMatching "${label}([.]${label})*";
  segments = builtins.attrValues r.zones ++ lib.optional (r.sync != null) r.sync;
  segment = {
    interface = required iface;
    subnet = required (types.strMatching "${ipPattern}/([1-9]|[12][0-9]|30)");
    addresses = required nodes;
  };
  tagged = {
    parent = required iface;
    vlan = required (types.ints.between 1 4094);
  };
  uplink = types.submodule (
    { config, ... }: {
      options = segment // {
        table = mkOption {
          type = types.ints.between 1 252;
          description = "Stable routing table ID and connection mark. Keep it unchanged when renaming or reordering an uplink.";
        };
        priority = mkOption {
          type = types.ints.positive;
          default = config.table;
          description = "Lower values take precedence for new connections.";
        };
        addresses = defaulted (types.nullOr nodes) null;
        gateway = required ip;
        vip = required ip;
        sqm = defaulted (types.nullOr (
          types.submodule {
            options = {
              downloadKbit = required types.ints.positive;
              uploadKbit = required types.ints.positive;
              overhead = defaulted (types.ints.between (-64) 256) 0;
              mpu = defaulted (types.ints.between 0 256) 0;
            };
          }
        )) null;
        source = mkOption {
          type = ip;
          readOnly = true;
          default = if config.addresses == null then config.vip else config.addresses.${r.node};
        };
      };
    }
  );
  dhcp = types.submodule {
    options = {
      start = required ip;
      end = required ip;
      # Persistent lease identity, independent of interface and zone ordering.
      subnetId = required (types.ints.between 1 4294967294);
      leaseSeconds = defaulted (types.ints.between 1 4294967294) 3600;
      # DHCP option 6 defaults to the zone's gateway (Unbound).
      dnsServer = defaulted (types.nullOr ip) null;
      reservations = defaulted (types.listOf (
        types.submodule {
          options = {
            mac = required mac;
            ip = required ip;
            hostname = required name;
          };
        }
      )) [ ];
    };
  };
  zone = types.submodule {
    options = segment // {
      parent = defaulted (types.nullOr iface) null;
      vlan = defaulted (types.nullOr (types.ints.between 1 4094)) null;
      vip = required ip;
      management = defaulted types.bool false;
      internet = defaulted types.bool false;
      dhcp = defaulted (types.nullOr dhcp) null;
    };
  };
  displayText =
    max:
    types.strMatching "[^[:space:][:cntrl:]]([^[:cntrl:]]{0,${toString (max - 2)}}[^[:space:][:cntrl:]])?";
  noTraversal = path: builtins.match ".*/[.][.]?(/.*)?" path == null;
  validDriver =
    args:
    args == [ "lg-swtg124as" ]
    || (
      builtins.length args == 2
      && builtins.head args == "nwa50ax-pro"
      && builtins.match "[0-9a-f]{64}" (builtins.elemAt args 1) != null
    );
  validExecutable =
    exe:
    builtins.match "${builtins.storeDir}/[0-9abcdfghijklmnpqrsvwxyz]{32}-[a-zA-Z0-9+._?=-]+(/[^/[:cntrl:]]+)*" exe
    != null
    && noTraversal exe;
  validatePoll =
    poll:
    if poll == null then
      null
    else
      assert lib.assertMsg (
        (poll.driver != null) != (poll.command != null)
      ) "router: specify exactly one of poll.driver and poll.command.";
      assert lib.assertMsg (poll.driver == null || validDriver poll.driver)
        "router: poll.driver requires lg-swtg124as alone or nwa50ax-pro with a lowercase SHA-256 certificate pin.";
      assert lib.assertMsg (
        poll.driver == null || poll.credentialFile != null
      ) "router: bundled drivers require poll.credentialFile.";
      assert lib.assertMsg (
        poll.command == null || validExecutable (builtins.head poll.command)
      ) "router: a poll command must start with an absolute Nix store executable.";
      poll;
  devicePoll = types.submodule {
    options = {
      driver = mkOption {
        type = types.nullOr (types.nonEmptyListOf types.str);
        default = null;
        description = "Bundled driver name and non-secret arguments, instead of command.";
      };
      command = mkOption {
        type = types.nullOr (types.nonEmptyListOf types.str);
        default = null;
        description = ''
          External provider executable and non-secret arguments. The device IPv4
          address is appended. Print one JSON report to stdout on success.
        '';
      };
      credentialFile = mkOption {
        type = types.nullOr (
          types.addCheck (types.strMatching "/run/([a-zA-Z0-9._-]+/)*[a-zA-Z0-9._-]+") noTraversal
        );
        default = null;
        description = "Runtime secret file supplied to the provider as $CREDENTIALS_DIRECTORY/login.";
      };
      interval = mkOption {
        type = types.ints.between 5 3600;
        default = 120;
        description = "Seconds between device samples while the dashboard is visible.";
      };
    };
  };
  dashboardDevice = types.submodule {
    options = {
      kind = defaulted (types.enum [
        "switch"
        "router"
        "access-point"
        "device"
      ]) "device";
      zone = required (types.enum (builtins.attrNames r.zones));
      parent = defaulted (types.nullOr (types.strMatching label)) null;
      port = defaulted (types.nullOr (displayText 32)) null;
      ip = defaulted (types.nullOr ip) null;
      mac = defaulted (types.nullOr mac) null;
      label = defaulted (types.nullOr (displayText 80)) null;
      management = defaulted (types.nullOr (
        types.enum [
          "http"
          "https"
        ]
      )) null;
      poll = mkOption {
        type = types.nullOr devicePoll;
        default = null;
        apply = validatePoll;
        description = "Read-only telemetry from a bundled driver or an external command.";
      };
    };
  };
in
{
  imports = [
    ./network.nix
    ./firewall.nix
    ./sqm.nix
    ./wan.nix
    ./services.nix
    ./ha.nix
    ./inspection.nix
    ./dashboard.nix
    ./providers.nix
  ];

  options.my.router = {
    mode = mkOption {
      type = types.enum [
        "standalone"
        "ha"
      ];
      default = "standalone";
      description = "Standalone owns its gateway addresses directly. HA uses VRRP, a dedicated sync VLAN and per-node probe addresses.";
    };
    node = mkOption {
      type = types.strMatching label;
      default = config.networking.hostName;
    };
    ha = defaulted (types.nullOr (
      types.submodule {
        options = {
          primary = required (types.strMatching label);
          standby = required (types.strMatching label);
          virtualRouterId = required (types.ints.between 1 255);
          primaryPriority = defaulted (types.ints.between 1 254) 150;
          standbyPriority = defaulted (types.ints.between 1 254) 100;
        };
      }
    )) null;
    # Leave empty when physical NICs already have stable names.
    macAddresses = defaulted (types.attrsOf unicastMac) { };
    wanInterfaces = mkOption {
      internal = true;
      readOnly = true;
      type = types.listOf iface;
      default = lib.unique (map (p: p.interface) r.paths);
    };
    lanInterfaces = mkOption {
      internal = true;
      readOnly = true;
      type = types.listOf iface;
      default = lib.unique (map (s: if s.parent == null then s.interface else s.parent) segments);
    };
    uplinks = mkOption {
      type = types.attrsOf uplink;
      description = "Named IPv4 uplinks with individual gateways and routing tables. Several may share an interface.";
    };
    # Derive the order once. Attribute name ordering must not set the WAN policy.
    paths = mkOption {
      internal = true;
      readOnly = true;
      type = types.listOf types.raw;
      default = builtins.sort (a: b: a.priority < b.priority) (
        lib.mapAttrsToList (name: u: u // { inherit name; }) r.uplinks
      );
    };
    zones = required (types.attrsOf zone);
    portForwards = mkOption {
      description = "Forward an uplink's TCP or UDP port to a static address in a LAN zone. The destination port defaults to the public port.";
      default = [ ];
      type = types.listOf (
        types.submodule (
          { config, ... }:
          {
            options = {
              # Never move an exposed service just because WAN preference changed.
              uplink = required (types.enum (builtins.attrNames r.uplinks));
              zone = required name;
              protocol = required transport;
              port = required forwardPort;
              destination = required ip;
              destinationPort = defaulted forwardPort config.port;
            };
          }
        )
      );
    };
    sync = defaulted (types.nullOr (types.submodule { options = segment // tagged; })) null;
    targets = required (types.listOf ip);
    # Only enable when the configured probe targets serve DNS over UDP and TCP.
    dnsProbes = defaulted types.bool false;
    probeIntervalSeconds = defaulted (types.ints.between 1 60) 1;
    probeTimeoutSeconds = defaulted (types.ints.between 1 30) 1;
    dnsProbeIntervalSeconds = defaulted (types.ints.between 1 3600) 5;
    selectorSeconds = mkOption {
      internal = true;
      readOnly = true;
      type = types.ints.positive;
      # Allow a full probe after a fast round plus bounded application time.
      default = r.probeIntervalSeconds + r.probeTimeoutSeconds + 4;
    };
    failureRounds = defaulted (types.ints.between 1 60) 3;
    recoverySeconds = defaulted (types.ints.between 1 3600) 30;
    # Empty means the entire management zone, never another zone or WAN.
    administrators = defaulted (types.listOf ip) [ ];
    dashboard = defaulted (types.nullOr (
      types.submodule {
        options = {
          package = mkOption {
            type = types.package;
            default = pkgs.callPackage ../dashboard/package.nix { };
            defaultText = "The bundled router dashboard package";
            description = "Package providing both router-dashboard and router-device.";
          };
          domain = mkOption {
            type = types.strMatching domain;
            description = "Private dashboard name. Configure its DNS-01 provider with security.acme.certs.<domain>.";
          };
          activeDomain = mkOption {
            type = types.nullOr (types.strMatching domain);
            default = null;
            description = "Shared HTTPS name that follows the management VIP. Use the same name on both nodes.";
          };
          port = defaulted forwardPort 443;
          devices = mkOption {
            type = types.attrsOf dashboardDevice;
            apply =
              devices:
              assert lib.assertMsg (builtins.all (key: builtins.match label key != null) (
                builtins.attrNames devices
              )) "router: dashboard device keys must be lowercase DNS labels.";
              devices;
            default = { };
            description = ''
              Dashboard-only topology keyed by stable lowercase DNS labels. A device
              attaches to its zone unless parent names another device in that zone.
              Port describes the connection on the parent. IP and MAC identify
              clients without changing DHCP or DNS. An IP is required for polling
              or a management link (http or https).
            '';
          };
          basicAuthFile = mkOption {
            type = types.strMatching "/run/[a-zA-Z0-9._/-]+";
            description = "Runtime path to a dedicated htpasswd file readable by Traefik, never a hash in the Nix store.";
          };
        };
      }
    )) null;
    dnsForwarders = mkOption {
      description = "DNS-over-TLS resolvers. Connect to each IPv4 address on TCP 853 and verify its certificate against tlsName.";
      type = types.listOf (
        types.submodule {
          options = {
            address = required ip;
            tlsName = required (
              types.addCheck (types.strMatching domain) (
                host: builtins.stringLength host <= 253 && builtins.match ipPattern host == null
              )
            );
          };
        }
      );
    };
    localDomain = mkOption {
      type = suffix;
      description = "DHCP domain and local DNS suffix for router, node, zone and reserved host names. Unknown names stay local.";
    };
    localZones = mkOption {
      type = types.listOf suffix;
      default = [ ];
      description = "Additional DNS suffixes kept local. Unknown names return NXDOMAIN instead of being forwarded.";
    };
    # Redirect the whole subtree, with the most specific mapping winning.
    dnsOverrides = defaulted (types.addCheck (types.attrsOf ip) (
      records: builtins.all (key: builtins.match domain key != null) (builtins.attrNames records)
    )) { };
    dnsPolicyZones = defaulted (types.addCheck (types.attrsOf types.path) (
      zones: builtins.all (key: builtins.match label key != null) (builtins.attrNames zones)
    )) { };
    urlhausFile = defaulted (types.nullOr types.path) null;
    # Exceptions apply to downloaded lists only, not explicit local blocks.
    allowedDomains = defaulted (types.listOf (types.strMatching "([*][.])?${domain}")) [ ];
    blockedDomains = defaulted (types.listOf (types.strMatching domain)) [ ];
    blockedAddresses = defaulted (types.listOf ip) [ ];
    inspection = defaulted (types.enum [
      "off"
      "alert"
      "block"
    ]) "off";
    rulesFile = mkOption {
      type = types.nullOr (types.either (types.enum [ "protocol-events" ]) types.path);
      default = null;
      description = ''
        Reviewed Suricata rules file or "protocol-events" for the pinned engine's
        bundled protocol signatures. Block mode requires an explicit selection.
      '';
    };
    inspectSids = defaulted (types.listOf types.ints.positive) [ ];
    # Explicit, directional exceptions. Return traffic uses connection state.
    permits = defaulted (types.listOf (
      types.submodule {
        options = {
          from = required name;
          to = required name;
          protocol = required transport;
          port = required types.port;
          destination = required ip;
        };
      }
    )) [ ];
  };

  config.assertions = import ./validate.nix { inherit lib r; } ++ [
    {
      assertion =
        config.services.openssh.ports != [ ] && builtins.all (p: p > 0) config.services.openssh.ports;
      message = "Router management requires at least one valid OpenSSH port.";
    }
  ];
  config.systemd.network.links = lib.mapAttrs' (
    interface: address:
    lib.nameValuePair "10-router-${interface}" {
      matchConfig.MACAddress = address;
      linkConfig.Name = interface;
    }
  ) r.macAddresses;
  # A first-boot crash can leave nonempty but unreadable host keys. The
  # generator skips those on reboot. Flush once after key generation,
  # before sshd offers the new identity to management clients.
  config.systemd.services.sshd-keygen.postStart = lib.mkIf config.services.openssh.generateHostKeys ''
    ${pkgs.coreutils}/bin/sync -f /etc/ssh
  '';
  config.services.openssh = {
    enable = true;
    openFirewall = lib.mkForce false;
    settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
      PermitRootLogin = "prohibit-password";
      X11Forwarding = false;
    };
  };
}
