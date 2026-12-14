{ pkgs, ... }:

let
  refreshRate = "120";   # предпочтительная частота кадров для gsc (÷ под ваш монитор)
in
# Десктопный gaming-профиль. Импортируется только на хосте `desktop`
# (Intel CPU + AMD GPU). Домашние (home-manager) части живут в modules/games/core.nix.
#
# Здесь — системный слой:
#   - Steam + gamescope-обёртка запуска игр
#   - zram поверх дискового swap (убирает stutter от HDD-swap)
#   - XanMod ядро (лучшая interactivity / 1% lows на десктопе)
#   - GameMode: правила governor/renice для игр
#   - amdgpu (RADV) Vulkan-переменные
#   - CPU governor = performance, I/O scheduler под накопитель, TRIM
{
  # ── Steam + Gamescope ─────────────────────────────────────────────────────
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

  # ── Память: zram поверх HDD-swap (убирает stutter при переполнении RAM) ────
  zramSwap = {
    enable = true;
    memoryPercent = 50;   # ~8G zram на 16GL RAM
    priority = 10;        # выше дискового swap (меньше = раньше)
    algorithm = "zstd";
  };

  # ── Ядро: XanMod (interactivity / 1% lows, откатывается легко) ─────────────
  boot.kernelPackages = pkgs.linuxPackages_xanmod;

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

  # ── Vulkan / amdgpu (RADV) ──────────────────────────────────────────────────
  environment.variables = {
    AMD_VULKAN_ICD = "RADV";
    RADV_PERFTEST = "aco";        # ACO-компилятор шейдеров (уже по умолчанию, фиксируем явно)
  };

  # ── CPU: performance governor на стационарном десктопе ──────────────────────
  powerManagement.cpuFreqGovernor = "performance";

  # ── Диски: I/O scheduler + TRIM ──────────────────────────────────────────────
  services.udev.extraRules = ''
    # HDD: mq-deadline (лучше для одиночных очередей, типичный desktop)
    ACTION=="add|change", KERNEL=="sd[a-z]", ATTR{queue/rotational}=="1", ATTR{queue/scheduler}="mq-deadline"
    # NVMe/SSD: none (polling, минус лишняя задержка)
    ACTION=="add|change", KERNEL=="nvme[0-9]n[0-9]", ATTR{queue/scheduler}="none"
  '';
  services.fstrim.enable = true;
}