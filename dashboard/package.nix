{ buildGoModule, lib }:
buildGoModule {
  pname = "router-dashboard";
  version = "1.0.0";
  src = ./.;
  vendorHash = "sha256-pNgcF/gmk00fAA+Pqy50Md5qA3/rBsAbl6sYTrvBu7I=";
  env.CGO_ENABLED = "0";
  ldflags = [
    "-s"
    "-w"
  ];
  meta = {
    description = "Read-only router status collector and live dashboard";
    mainProgram = "router-dashboard";
    platforms = lib.platforms.linux;
  };
}
