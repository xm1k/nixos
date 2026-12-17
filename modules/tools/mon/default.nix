{ pkgs, ... }:

# mon: управление мониторами в niri (обёртка над `niri msg output`). Source: ./src.
# Раскладку сохраняет в ~/.config/niri/outputs.kdl (подключается include из niri.nix).
# Яркость — через ddcutil (DDC/CI), нужен hardware.i2c и группа i2c.
# После изменения go.mod обнови vendorHash (собери с lib.fakeHash и возьми хеш из ошибки).
let
  mon = pkgs.buildGoModule {
    pname = "mon";
    version = "0.2.0";
    src = ./src;
    vendorHash = "sha256-7K17JaXFsjf163g5PXCb5ng2gYdotnZ2IDKk8KFjNj0=";
    env.CGO_ENABLED = "0";
    ldflags = [ "-s" "-w" ];
    nativeBuildInputs = [ pkgs.installShellFiles pkgs.makeWrapper ];
    postInstall = ''
      installShellCompletion --cmd mon \
        --bash <($out/bin/mon completion bash) \
        --zsh <($out/bin/mon completion zsh) \
        --fish <($out/bin/mon completion fish)
      wrapProgram $out/bin/mon --prefix PATH : ${pkgs.lib.makeBinPath [ pkgs.ddcutil ]}
    '';
    meta.mainProgram = "mon";
  };
in
{
  environment.systemPackages = [ mon pkgs.ddcutil ];
  hardware.i2c.enable = true; # i2c-dev, группа i2c, udev-правила
  users.users.xm1k.extraGroups = [ "i2c" ];
}
