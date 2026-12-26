# Network map plugins

Declare the devices the router may contact, not the cabling. Each plugin reads one device and prints a JSON report. The dashboard combines these reports with its own LAN addresses, DHCP and neighbor cache. It never scans the LAN or sends device credentials to a browser.

## Use a bundled reader

Add a module like this to the `modules` list in the [flake example](README.md#flake-setup). Adapt the addresses, zone and runtime paths. Omit the AP until you have verified its certificate.

```nix
{
  my.router.dashboard.devices = {
    core = {
      kind = "switch";
      zone = "lan";
      ip = "192.0.2.2";
      poll = {
        driver = [ "lg-swtg124as" ];
        credentialFile = "/run/secrets/switch-login";
        interval = 15;
      };
    };
    office = {
      kind = "access-point";
      zone = "lan";
      ip = "192.0.2.3";
      management = "https";
      poll = {
        driver = [ "nwa50ax-pro" "<verified-sha256-hex>" ];
        credentialFile = "/run/secrets/ap-login";
        interval = 5;
      };
    };
  };
}
```

For each polled device, set either `poll.driver` for a bundled reader or `poll.command` for an external plugin, never both. The module supplies the binaries. To override `my.router.dashboard.package`, provide one package containing both `bin/router-dashboard` and `bin/router-device`.

Bundled readers require `poll.credentialFile`. Provide each login as a root-only runtime file with the username on line one and password on line two. Use a monitoring account where possible. Never put passwords in Nix values, arguments or reports. `management` is optional: `http` or `https` adds a link to the device's own login page, not a proxy or a way to change settings from the dashboard.

- **LG-SWTG124AS** (tested on V1.9): reads identity, firmware, link speed, packet and error counters, VLAN membership, aggregation groups and dynamic MAC entries. The console sends credentials over **unencrypted HTTP**. Use only on a trusted management network. Logging in may interrupt a manual admin session. This firmware doesn't expose CPU, memory or byte counts on the monitored pages.
- **Zyxel NWA50AX PRO** (tested on standalone V7.12): reads hostname, firmware, CPU, memory, uptime, management VLAN, Ethernet and radio traffic, and associated stations. Supply the verified SHA-256 digest of the DER leaf certificate as 64 lowercase hex characters, without colons. A certificate change stops polling until you verify and replace the pin.

## When devices are queried

The first visible dashboard opens `/events` and triggers a full refresh. All viewers of the same router share one worker per device. Hiding or closing the last tab stops new queries. After five seconds without viewers the workers cancel any remaining query, log out and exit. Returning during that grace period reuses the session and requests a full refresh. A direct event-stream client also counts as a viewer. The HTML page and `/status.json` alone only read cached data. Local router samples continue every second.

The bundled readers reuse a login per device. With the example intervals, switch ports refresh every 15 seconds and the forwarding table every 30. AP traffic and statistics refresh every 5 seconds and Wi-Fi associations every 10. The intervening samples carry forward the last associations, not the traffic counters. These intervals are starting points, not hardware guarantees. Increase them if a device struggles.

## Write a plugin

Any packaged executable can be a plugin. No change to the Go binary is required. This synthetic example adds a switch and one learned client without using credentials:

```nix
{ pkgs, ... }:
{
  my.router.dashboard.devices.demo = {
    kind = "switch";
    zone = "lan";
    ip = "192.0.2.4";
    poll.command = [
      (toString (pkgs.writeShellScript "demo-switch" ''
        printf '{"version":1,"ip":"%s","model":"Demo","ports":[{"name":"8","up":true,"macs":["02:00:00:00:00:ab"]}]}\n' "$1"
      ''))
    ];
  };
}
```

`poll.command` starts with an absolute Nix store executable followed by any non-secret arguments. The runner appends the configured IPv4 address as the last argument. If `credentialFile` is set, read `$CREDENTIALS_DIRECTORY/login`. Each device has an isolated systemd service with IPv4 access restricted to that device. Its Go worker runs your executable once per sample with a 20-second deadline and never overlaps calls. Use absolute paths for helpers. Install only trusted readers: the plugin can use its assigned credential and its report is visible to dashboard users.

Print one version 1 object on stdout and exit zero. Exit nonzero on failure. Omit unavailable measurements rather than reporting zero. The [Go schema](dashboard/internal/status/reports.go) defines all keys. For example:

```json
{
  "version": 1,
  "hostname": "office",
  "model": "Example AP",
  "firmware": "1.2",
  "ip": "192.0.2.3",
  "mac": "02:00:00:00:00:03",
  "cpu": 0,
  "memory": 34,
  "ports": [
    {"name": "LAN", "up": true, "uplink": true, "speedMbps": 2500, "rxBytes": 1234, "txBytes": 5678},
    {"name": "Radio 1", "mode": "Wi-Fi", "vlans": "10 tagged", "rxPackets": 18, "txPackets": 90, "errors": 0}
  ],
  "clients": [{"mac": "02:00:00:00:00:ab", "port": "Radio 1", "ip": "192.0.2.20", "vlan": 10}],
  "stats": {"Uptime": "4 days"}
}
```

Use `clients` for direct associations, `peerMac` on a port for a directly observed neighbor, and `macs` for learned addresses. Mark router-facing ports `uplink` when known. A learned path is not proof of a direct cable. Explicit parents win, then direct observations, then the nearest unambiguous downstream switch. Down ports, uplinks and stale reports don't establish links. The map leaves conflicts unresolved and adds up to 1,024 discovered clients, prioritizing direct associations.

Keep port names stable. `speedMbps` is the negotiated link speed, not throughput. Supply cumulative `rxBytes` and `txBytes` from the port’s perspective, not precomputed rates. The collector uses the elapsed time between reports to compute average bits per second. It omits missing or reset directions, stale observations and down links. Radio totals and shared switch port totals aren't assigned to individual clients.

The collector rejects unknown keys, duplicate port names, invalid unicast addresses, mismatched device IPs, percentages outside 0–100, and plugin-supplied `observed`, `stale` or `rates`. Use short printable labels without URLs or markup (128 bytes, 512 for VLANs). Per report: 256 KiB, 256 ports, 4,096 learned MACs, 1,024 clients and 32 string stats. Configure up to 32 pollers. `poll.interval` is 5–3,600 seconds (default 120). In device-key order, the collector skips whole reports that would exceed 512 KiB, 1,024 ports or 8,192 learned addresses plus clients across the snapshot.

Check `router-poll-<id>.path` and, with the dashboard visible, `router-poll-<id>.service` if a device shows **Unavailable**. A failed command leaves the previous report in place. Repeated failures delay retries. The collector marks data **Stale** after two intervals plus 30 seconds, or immediately if a replacement fails validation. The router and dashboard continue running without it.
