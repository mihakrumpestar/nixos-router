# nixos-router

A NixOS module for an IPv4 router and firewall with automatic WAN failover and an optional read-only dashboard.

## Flake setup

Add `nixos-router` to your `flake.nix` and include `nixos-router.nixosModules.default` in the router host's `modules` list. Keep your existing `nixpkgs` input and host configuration.

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    nixos-router = {
      url = "github:mihakrumpestar/nixos-router";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { nixpkgs, nixos-router, ... }: {
    nixosConfigurations.edge = nixpkgs.lib.nixosSystem {
      modules = [
        ./configuration.nix
        nixos-router.nixosModules.default
        ./router.nix
      ];
    };
  };
}
```

**Before activation:** Set up SSH keys and keep a console open. The module takes over networking and firewall policy, disables IPv6 and turns off SSH password login. Test on an isolated LAN so Kea doesn't compete with your current DHCP server.

## Router configuration

Save this as `router.nix` next to `flake.nix`. The example puts fiber and LTE on `wan0` and an untagged LAN on `lan0`. Replace the interface names, WAN addresses, probe targets and DNS resolver details before use. The example WANs and resolver aren't routable on the internet.

```nix
{
  networking.hostName = "edge";

  my.router = {
    localDomain = "home.arpa";
    targets = [ "203.0.113.8" "203.0.113.9" ];
    dnsForwarders = [
      { address = "203.0.113.53"; tlsName = "resolver.example.org"; }
    ];

    uplinks.fiber = {
      interface = "wan0";
      table = 101;
      priority = 10;
      subnet = "192.0.2.0/24";
      gateway = "192.0.2.1";
      vip = "192.0.2.10";
    };
    uplinks.lte = {
      interface = "wan0";
      table = 102;
      priority = 20;
      subnet = "198.51.100.0/24";
      gateway = "198.51.100.1";
      vip = "198.51.100.10";
    };

    zones.lan = {
      interface = "lan0";
      subnet = "10.77.1.0/24";
      vip = "10.77.1.1";
      addresses.edge = "10.77.1.2";
      management = true;
      internet = true;
      dhcp = {
        subnetId = 1;
        start = "10.77.1.100";
        end = "10.77.1.199";
      };
    };
  };
}
```

- **WAN:** Lower `priority` wins. Keep `table` stable because it also identifies the uplink in connection tracking. Remove `uplinks.lte` for a single WAN, or change its `interface` for a separate cable.
- **LAN:** DHCP clients use `10.77.1.1` as their gateway and sole DNS server.
- **Management:** SSH to `10.77.1.2`. The key in `addresses.edge` matches the hostname by default. Set `administrators` to restrict access to specific IPs. An empty list allows the whole management zone.

See the [module options](modules/router.nix), [validation rules](modules/validate.nix) and [test network](tests/site.nix) for VLANs, reservations and additional uplinks.

### WAN failover

The [WAN controller](modules/wan.sh) probes each gateway's internet path through its own [routing table](modules/network.nix), even when both share a NIC. Probes use ICMP. Set `dnsProbes = true` if the targets also answer DNS over UDP and TCP.

By default, the router switches new connections to LTE after three failed rounds on fiber, provided LTE is healthy. Existing fiber sessions usually need to reconnect because the public IP changes. After 30 seconds of stable fiber service, new connections use fiber again. Existing LTE sessions stay on LTE.

If both links fail, local DNS, DHCP and management stay available. The first working link takes over immediately.

### Services and policy

- [Firewall](modules/firewall.nix): nftables blocks traffic between zones unless `permits` allows it. Each `portForwards` entry names the uplink to use for replies.
- [DHCP and DNS](modules/services.nix): Kea handles leases and reservations. Unbound serves local records, split DNS and blocklists with exceptions. It uses DNS over TLS upstream and plain DNS on the LAN.
- [Traffic shaping](modules/sqm.nix): Set `sqm` per uplink to limit bufferbloat with CAKE. Leave it unset on LTE to shape only fiber.
- [Inspection](modules/inspection.nix): Suricata defaults to `off`. Use `alert` to observe traffic. For `block`, set `rulesFile = "protocol-events";` for the bundled signatures or supply a reviewed rules file, then list the SIDs to drop in `inspectSids`. If Suricata stops, nftables still enforces the firewall rules.

### Dashboard

Set `my.router.dashboard.domain`, point `basicAuthFile` at a dedicated htpasswd file under `/run`, and configure ACME DNS-01. [Traefik](modules/dashboard.nix) serves authenticated HTTPS on the management LAN.

**Overview** shows WAN health, CPU, memory and up to 15 minutes of traffic. Search **Devices** for infrastructure or **Clients** for endpoints. Select a row to trace its path in **Topology**. **Services** covers DNS and DHCP. **Security** shows firewall counters, port forwards and inspection alerts.

In **Topology**, drag to move and use the wheel or pinch to zoom at the pointer. Arrow keys or WASD pan, `+` and `-` zoom, `F` fits the map, `0` restores 100% and `/` searches. On busy networks the map opens with infrastructure only. Toggle **Clients** or search for an endpoint to see its path.

Follow each wire from the port above to the port below. The map shows link speed and state beside the wire. Select a port to highlight its peer and inspect counters and mapped devices. Up and Down describe the port, not device power.

Arrows show measured traffic toward devices (↓) and toward the router or WAN (↑). **Live** uses one-second router samples. Polled ports show an average over the displayed interval when byte counters are available. Packet counts and radio totals aren't estimates of client throughput.

Visible dashboard tabs share one polling cycle per device. Hiding the last tab pauses device queries. Returning triggers a refresh. Router history continues even when nobody is watching.

The DHCP table shows **Active** leases by default. Select **Past** to see up to 256 recently ended leases or **All** to search both lists. History comes from local Kea records, not a permanent archive. Past leases don't add devices to the map.

For automatic links, [configure a device plugin](device-plugins.md) for each managed switch or access point. The map uses Wi-Fi associations and learned MAC addresses to place clients. Select a device to see its ports, VLANs and counters. You can also declare known links by hand:

```nix
{
  my.router.dashboard.devices = {
    core = { kind = "switch"; zone = "lan"; label = "Core switch"; };
    office = { kind = "access-point"; zone = "lan"; parent = "core"; port = "8"; };
    printer = { zone = "lan"; parent = "office"; mac = "02:00:00:00:00:aa"; };
  };
}
```

Use `switch`, `router`, `access-point` or `device` (default). An explicit `parent` in the same zone takes precedence over discovery. Unresolved devices stay under their LAN. Match by `mac`, `ip` or both. The map doesn't configure DHCP, DNS or firewall rules.

## Deployment

Deploy `edge` with your usual NixOS deployment tool. For example, from your flake directory, if your SSH key is authorized for root on the router:

```sh
nixos-rebuild switch --flake .#edge --target-host root@10.77.1.2
```

Keep console access available when changing network settings remotely. A deployment can succeed even if a firewall rule locks you out. Verify a fresh SSH login, DNS and forwarded traffic from the LAN.

## Testing

From the `nixos-router` checkout, run the same checks as CI on `x86_64-linux`:

```sh
devenv shell -- task ci
```

Entering `devenv shell` installs `task ci` as the pre-commit hook. The [Taskfile](Taskfile.yml) scans staged changes, the working tree and Git history, runs linting and Go race tests, and checks the WAN controller and polling configuration.

Use a full clone for the history scan. Keep credentials outside the checkout: Nix copies flake sources into the store before running checks.

Run `nix flake check` with KVM for the full [VM suite](tests/default.nix). Isolated VMs simulate both providers and test routing, firewall rules, inspection and failover. No modem is required. Build the dashboard alone with `nix build .#router-dashboard`.

**Router HA is experimental.** The [pair tests](tests/scenario.nix) exercise Keepalived, conntrackd and Kea hot standby, including takeover of an idle NAT connection. The [public module](default.nix) rejects HA until we can prevent two routers from becoming active during a partition and safely recover DHCP with only one client requesting a lease.

## Why I built it

I wanted to rebuild my home router on a blank VM from Git and encrypted secrets. I didn't want to restore an appliance backup, repeat a list of GUI changes or keep a separate Terraform or Pulumi state file. I still wanted live traffic graphs and a quick way to check a DHCP lease. That's why the dashboard is read-only.

My LTE modem plugs into the switch on the ISP router. Fiber and LTE use different subnets but share one cable to the VM.

```text
Fiber ── ISP router and switch ── wan0 [ nixos-router ] lan0 ── LAN
                 │
             LTE modem
```

When the fiber gets cut, `wan0` stays up. A ping meant to check fiber can still succeed over LTE. I needed to probe each gateway separately. I also wanted a download that started on LTE to finish on LTE when fiber came back. Both paths still depend on the ISP switch having power.

I was using OPNsense CE, but I was never the fan of its UI and settings. Now chose NixOS because I could put the routing policy and the rest of the machine in the same configuration, then test a fiber cut in VMs. The next goal is to keep established connections alive if either of my two Proxmox workers fails.

### Projects I looked at

- [sensr's performance evaluation](https://github.com/itpick/sensr/blob/main/docs/research/07-performance-evaluation.md) compared forwarding performance and latency under load. Its results are for that lab, not this router.
- [VyManager](https://github.com/Community-VyProjects/VyManager) and [budimanjojo/vyos-config](https://github.com/budimanjojo/vyos-config) showed two ways to manage VyOS. The latter's migration note got me thinking about access to replacement images years later.
- [wrtix](https://github.com/DictXiong/wrtix), [dewclaw](https://github.com/MakiseKurisu/dewclaw) and [openwrt-nix](https://github.com/lonerOrz/openwrt-nix) took different approaches to managing OpenWrt from Nix. I was interested in how they handled deleted settings and rollback after losing SSH.
- On NixOS, I looked at [stepbrobd/router](https://github.com/stepbrobd/router) for VM tests, [LunNova's router](https://github.com/LunNova/nixos-configs/blob/dev/hosts/router/default.nix) for a working host configuration, [NixRTR/nixos-router](https://github.com/NixRTR/nixos-router) for the dashboard and [chayleaf/nixos-router](https://github.com/chayleaf/nixos-router) for network definitions and validation.
- Good inspiration for a dashboard is also [homelable](https://github.com/pouzor/homelable).

## License

[MIT](LICENSE) © 2026 Miha Krumpestar
