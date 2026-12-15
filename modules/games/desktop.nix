{ pkgs, ... }:

# Железозависимые gaming-настройки хоста `desktop` (Intel CPU + AMD GPU).
# Общие (не привязанные к железу) части в modules/games/base.nix, который
# подключается на всех хостах через hosts/default.
{
  # ── Ядро: XanMod (interactivity / 1% lows, откатывается легко) ─────────────
  boot.kernelPackages = pkgs.linuxPackages_xanmod;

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