{
  pkgs,
  host ? null,
}:
let
  # VDE networks, not 802.1Q tags. Each ISP gets its own physical link.
  # The upstreams route (never NAT) to a third, isolated "Internet" switch.
  wan = 1;
  lan = 2;
  internet = 3;
  backup = 4;
  isolated = 5;
  nic = vlan: {
    inherit vlan;
    assignIP = false;
  };
  address = ip: {
    address = ip;
    prefixLength = 24;
  };
  upstream = link: gateway: outside: {
    virtualisation.interfaces = {
      eth1 = nic link;
      eth2 = nic internet;
    };
    networking.firewall.enable = false;
    boot.kernel.sysctl."net.ipv4.ip_forward" = 1;
    networking.interfaces = {
      eth1.ipv4.addresses = [ (address gateway) ];
      eth2.ipv4.addresses = [ (address outside) ];
    };
    environment.systemPackages = [ pkgs.netcat-openbsd ];
  };
  test =
    {
      pair ? false,
      inspection ? false,
    }:
    let
      site = import ./site.nix { inherit pair; };
      solo = !pair && !inspection;
      blocked = "203.0.113.81";
      # Only the remote VM has this zone. Distinct names force new lookups
      # through the router's resolver as the preferred WAN changes.
      authority = pkgs.writeText "wan.example.org.zone" ''
        $ORIGIN wan.example.org.
        $TTL 60
        @ IN SOA ns hostmaster 1 60 60 60 60
        @ IN NS ns
        ns IN A ${endpoint}
        initial IN A ${endpoint}
        failover IN A ${endpoint}
        recovery IN A ${endpoint}
      '';
      policy =
        if inspection || pair then
          {
            inspection = "block";
            rulesFile = ./inspection.rules;
            inspectSids = [ 1000002 ];
            blockedAddresses = [ blocked ];
          }
        else
          { };
      router =
        node:
        let
          labCredential = "/run/lab-switch.login";
          dashboard = {
            domain = "${node}.lab.example.org";
            activeDomain = "router.lab.example.org";
            port = 443;
            basicAuthFile = "/run/traefik/test.htpasswd";
            devices = {
              core = {
                kind = "switch";
                zone = "home";
                label = "Lab switch";
                ip = "10.77.1.10";
                management = "https";
                poll.credentialFile = labCredential;
                poll.interval = 5;
                poll.command = [
                  (toString (
                    pkgs.writeShellScript "read-lab-switch" ''
                      test "$#" -eq 2 && test "$1" = "Lab switch" && test "$2" = "10.77.1.10" || exit 1
                      test "$(<"$CREDENTIALS_DIRECTORY/login")" = "lab-only" || exit 1
                      echo '{"version":1,"hostname":"measured-switch","model":"LabSwitch9000","cpu":12,"ports":[{"name":"1","up":true,"speedMbps":1000}]}'
                    ''
                  ))
                  "Lab switch"
                ];
              };
              wireless = {
                kind = "access-point";
                zone = "home";
                parent = "core";
                port = "8";
                label = "Lab AP";
              };
              printer = {
                zone = "home";
                parent = "wireless";
                label = "Lab printer";
                inherit (builtins.head site.zones.home.dhcp.reservations) ip mac;
              };
            };
          };
          fixture = import ./dashboard.nix {
            inherit pkgs;
            r = { inherit dashboard; };
          };
        in
        {
          imports = [
            (if pair then ../modules/router.nix else ../.)
          ]
          ++ pkgs.lib.optional pair fixture.guest;
          # tmpfiles runs before sysinit.target, ahead of the first poll.
          systemd.tmpfiles.rules = pkgs.lib.optional pair "f ${labCredential} 0400 root root - lab-only";
          services.openssh.ports = [ 2207 ];
          my.router =
            site
            // policy
            // pkgs.lib.optionalAttrs pair { inherit dashboard; }
            // {
              inherit node;
            };
          virtualisation.interfaces = {
            eth1 = nic wan;
            eth2 = nic lan;
            eth3 = nic backup;
          }
          // pkgs.lib.optionalAttrs (!pair) { eth4 = nic isolated; };
          services.unbound.settings = {
            server.domain-insecure = [ "wan.example.org." ];
            stub-zone = [
              {
                name = "wan.example.org.";
                stub-addr = endpoint;
              }
            ];
          };
          environment.systemPackages = [
            pkgs.jq
            pkgs.nftables
          ];
        };
      fiberOutside = "203.0.113.1";
      lteOutside = "203.0.113.2";
      endpoint = "203.0.113.80";
    in
    pkgs.testers.runNixOSTest {
      name =
        if inspection then
          "router-inspection"
        else if pair then
          "router-pair"
        else
          "router-solo";
      sshBackdoor.enable = false;
      nodeDefaults = {
        # Non-empty vlans would implicitly configure 192.168.N.M on ethN.
        virtualisation.vlans = [ ];
        virtualisation.restrictNetwork = true;
        networking.useDHCP = false;
      };
      nodes = {
        edge-west = router "edge-west";
        fiber = upstream wan site.uplinks.fiber.gateway fiberOutside;
        lte = upstream backup site.uplinks.lte.gateway lteOutside;
        remote = {
          virtualisation.interfaces.eth1 = nic internet;
          networking.interfaces.eth1.ipv4 = {
            addresses = map address ([ endpoint ] ++ site.targets ++ (if inspection then [ blocked ] else [ ]));
            # No route back to LAN clients: only translated traffic can work.
            routes = [
              ((address "192.0.2.0") // { via = fiberOutside; })
              ((address "198.51.100.0") // { via = lteOutside; })
            ];
          };
          networking.firewall.allowedTCPPorts = [
            53
            80
          ];
          networking.firewall.allowedUDPPorts = [ 53 ];
          services.coredns = {
            enable = true;
            config = ''
              wan.example.org {
                file ${authority}
                log . "{remote} {type} {name} {rcode}"
              }
            '';
          };
          systemd.services.reflector = import ./reflector.nix pkgs 80;
        };
        client = {
          virtualisation.interfaces = {
            eth1 = nic lan;
          }
          // pkgs.lib.optionalAttrs (!pair) {
            eth2 = nic isolated;
          };
          systemd.network = {
            enable = true;
            networks."10-home" = {
              matchConfig.Name = "eth1";
              DHCP = "ipv4";
              dhcpV4Config.SendRelease = false;
            };
            networks."10-isolated" = pkgs.lib.mkIf (!pair) {
              matchConfig.Name = "eth2";
              DHCP = "ipv4";
              dhcpV4Config = {
                UseRoutes = false;
                UseGateway = false;
                UseDNS = false;
              };
            };
            # A second DHCP identity for Kea's two-client failover threshold.
            networks."10-printer" = {
              matchConfig.Name = "printer";
              DHCP = "ipv4";
              dhcpV4Config = {
                ClientIdentifier = "mac";
                UseRoutes = false;
                UseGateway = false;
                UseDNS = false;
              };
            };
          };
          environment.systemPackages = [
            pkgs.curl
            pkgs.dig
            pkgs.netcat-openbsd
          ];
        };
      }
      // (if pair then { edge-east = router "edge-east"; } else { });

      testScript =
        import ./scenario.nix { inherit site endpoint pair; }
        + (if pair then import ./ha-recovery.nix else "")
        + (
          if inspection then
            ''
              with subtest("only the approved SID blocks traffic on queue zero"):
                  primary.wait_for_unit("suricata.service", timeout=timeout)
                  primary.wait_until_succeeds(
                      "grep -Eq '^[[:space:]]*0[[:space:]]' /proc/net/netfilter/nfnetlink_queue",
                      timeout=timeout,
                  )
                  client.succeed(f"{request}fixture-advisory | grep -Fx {uplinks['fiber']['vip']}")
                  wait_for_event(primary, 1000001, "allowed")
                  client.fail(f"{request}fixture-promoted")
                  wait_for_event(primary, 1000002, "blocked")
                  log_command = "journalctl -u reflector.service -o cat --no-pager"
                  remote.succeed(f"{log_command} | grep -F 'GET /fixture-advisory '")
                  remote.fail(f"{log_command} | grep -F 'GET /fixture-promoted '")

              with subtest("a stalled listener builds a backlog without admitting blocked traffic"):
                  translated("fiber")
                  client.succeed(f"ping -4 -n -c1 -W1 {endpoint}")
                  fiber.succeed("ping -4 -n -c1 -W1 ${blocked}")
                  pid_command = "systemctl show -p MainPID --value suricata.service"
                  old_pid = int(primary.succeed(pid_command))
                  assert old_pid > 0
                  primary.succeed(f"kill -STOP {old_pid}")
                  # Preload a bounded burst on the isolated link while the
                  # listener cannot issue verdicts. A full queue may fail open.
                  burst = "ping -4 -n -q -c 512 -l 512 -s 512 -W 0.25 -w 2"
                  client.succeed(f"{burst} {endpoint} || test $? -eq 1")
                  backlog = "awk '$1 == 0 {print $3}' /proc/net/netfilter/nfnetlink_queue"
                  queued = int(primary.succeed(backlog))
                  assert queued > 0, queued
                  # No deadline here: even one reply must fail the test.
                  rc, output = client.execute("ping -4 -n -q -c 64 -l 64 -W 0.25 ${blocked}")
                  assert rc == 1, output
                  # The denied burst must not enter the queue. Allow a few
                  # retransmits from the preceding HTTP connections.
                  after_denials = int(primary.succeed(backlog))
                  assert queued <= after_denials < queued + 4, (queued, after_denials)
                  primary.wait_until_succeeds(
                      f"pid=$({pid_command}); test $pid -gt 0 && test $pid -ne {old_pid} && "
                      "grep -Eq '^[[:space:]]*0[[:space:]]' /proc/net/netfilter/nfnetlink_queue",
                      timeout=timedelta(seconds=20),
                  )
                  translated("fiber")
                  # A prior blocked request can be retransmitted during the
                  # listener-absent fail-open window. Correlate each phase by
                  # URI; all still match the same unanchored SID 1000002.
                  client.fail(f"curl -4fsS --max-time 3 --local-port 29004 {url}fixture-promoted-recovered")
                  wait_for_event(primary, 1000002, "blocked", port=29004)
                  remote.fail(f"{log_command} | grep -F 'GET /fixture-promoted-recovered '")

              with subtest("queue bypass preserves the independent firewall policy"):
                  primary.succeed("systemctl stop suricata.service")
                  primary.fail("systemctl is-active --quiet suricata.service")
                  primary.fail("grep -Eq '^[[:space:]]*0[[:space:]]' /proc/net/netfilter/nfnetlink_queue")
                  client.succeed(f"{request}fixture-promoted-bypass | grep -Fx {uplinks['fiber']['vip']}")
                  remote.wait_until_succeeds(
                      f"{log_command} | grep -Fx 'GET /fixture-promoted-bypass HTTP/1.1'", timeout=timeout
                  )
                  fiber.succeed("nc -zw 2 ${blocked} 80")
                  client.fail("curl -fsS --max-time 3 http://${blocked}/")
                  fiber.fail(f"nc -zw 2 {uplinks['fiber']['addresses']['edge-west']} 9100")
            ''
          else if solo then
            ''
              with subtest("controller stop closes forwarding; a reload restores the chosen LTE path"):
                  primary.succeed("systemctl stop router-wan.service")
                  primary.fail("systemctl is-active --quiet router-wan.service")
                  primary.succeed('test -z "$(ip -4 route show default)"')
                  client.fail(request)
                  primary.succeed("systemctl start router-wan.service")
                  preferred(primary, "fiber")
                  translated("fiber")
                  probes(fiber, False)
                  preferred(primary, "lte")
                  translated("lte")
                  primary.succeed("systemctl reload nftables.service")
                  preferred(primary, "lte")
                  translated("lte")
                  probes(fiber, True)
                  preferred(primary, "fiber")
                  translated("fiber")
            ''
          else
            ""
        );
    };
in
{
  router-preflight =
    assert import ./polling.nix { inherit pkgs; };
    pkgs.runCommand "router-preflight" { nativeBuildInputs = [ pkgs.jq ]; } ''
      cp ${../modules/wan.sh} wan.sh
      cp ${../modules/test-wan.sh} test-wan.sh
      bash test-wan.sh
      touch "$out"
    '';
  router-solo = test { };
  router-pair = test { pair = true; };
  router-inspection = test { inspection = true; };
}
// pkgs.lib.optionalAttrs (host != null) {
  router-deployment = import ./deployment.nix {
    inherit pkgs;
    r = host.my.router;
    sshPorts = host.services.openssh.ports;
  };
}
