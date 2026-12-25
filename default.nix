{ config, ... }:
{
  imports = [ ./modules/router.nix ];

  # Only the isolated VM tests may exercise paired operation for now.
  assertions = [
    {
      assertion = config.my.router.mode != "ha";
      message = "Router HA requires independent fencing and safe single-client DHCP recovery before deployment.";
    }
  ];
}
