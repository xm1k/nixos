{ pkgs, ... }:

let
  refreshRate = "120";   # предпочтительная частота кадров для gsc (÷ под ваш монитор)
in
# Общие gaming-настройки, не привязанные к конкретному железу.
# Применяются на всех хостах. Железозависимое (ядро, AMD, governor, udev) —
# в modules/games/desktop.nix (импортируется только на хосте desktop).
{
  # ── Steam ────────────────────────────────────────────────────────────────
  imports = [ ./steam-instance.nix ];   # steam-instance <id>: параллельные Steam

  programs.steam = {
    enable = true;
    remotePlay.openFirewall = true;
    dedicatedServer.openFirewall = true;
    localNetworkGameTransfers.openFirewall = true;
    package = pkgs.steam.override {
      extraArgs = "-cef-disable-gpu -no-cef-sandbox";
    };
  };

  environment.systemPackages = with pkgs; [
    pkgs.gamescope
    pkgs.corectrl
    # Обёртка: `gsc "<command>"` — запуск приложения в gamescope
    # (FSR + принудительный limit кадров, adaptive-sync)
    (pkgs.writeShellScriptBin "gsc" ''
      exec ${pkgs.gamescope}/bin/gamescope \
        -e --force-grab-cursor \
        --adaptive-sync \
        -r "${refreshRate}" \
        -- "$@"
    '')
  ];

  # ── Память: zram поверх дискового swap (убирает stutter при переполнении RAM) ──
  zramSwap = {
    enable = true;
    memoryPercent = 50;
    priority = 10;   # выше дискового swap (меньше = раньше)
    algorithm = "zstd";
  };

  # ── GameMode: система ─────────────────────────────────────────────────────
  programs.gamemode = {
    enable = true;
    settings.general = {
      desiredgov = "performance";   # в игре — performance governor
      softrealtime = "auto";
      renice = 10;                  # приоритет игрового процесса
      on_cpu_boost = "performance";
    };
  };

  services.fstrim.enable = true;
}