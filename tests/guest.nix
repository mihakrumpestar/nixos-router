{ r, switches }:
{ lib, ... }:
let
  macAddresses = builtins.mapAttrs (
    _: id: "02:00:00:00:01:${lib.toLower (lib.fixedWidthString 2 "0" (lib.toHexString id))}"
  ) switches;
  nic =
    device:
    let
      vlan = toString switches.${device};
    in
    [
      "-device virtio-net-pci,netdev=port${vlan},mac=${macAddresses.${device}}"
      ''-netdev vde,id=port${vlan},sock="$QEMU_VDE_SOCKET_${vlan}"''
    ];
in
{
  imports = [ ../. ];
  # Replay the evaluated host options, letting the module derive read-only
  # probe sources again. Only the isolated VDE switches see these NICs.
  my.router =
    removeAttrs r [
      "paths"
      "wanInterfaces"
      "lanInterfaces"
      "selectorSeconds"
    ]
    // {
      uplinks = builtins.mapAttrs (_: u: removeAttrs u [ "source" ]) r.uplinks;
      # Replay the inventory, never production providers or their credentials.
      dashboard =
        if r.dashboard == null then
          null
        else
          r.dashboard
          // {
            devices = builtins.mapAttrs (_: device: device // { poll = null; }) r.dashboard.devices;
          };
      inherit macAddresses;
    };
  # Put LAN first so only the production .link files can name the NICs.
  virtualisation.qemu.options = builtins.concatMap nic (r.lanInterfaces ++ r.wanInterfaces);
}
