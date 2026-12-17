{ pkgs, ... }:

# so-bg-guard — фоновые окна игр Steam (steam_app_*) держит в узде:
#   * не в фокусе: CPUQuota/CPUWeight/IOWeight/MemoryHigh на systemd-scope игры,
#     звук потоков игры в PipeWire глушится, раз в 30–90 с в окно шлётся
#     синтетическое движение мыши (анти-AFK);
#   * в фокусе: лимиты и звук возвращаются.
# Управление/диагностика: `so-bg-guard --status`; лимиты — переменные SO_BG_*.
let
  python = pkgs.python3.withPackages (ps: [ ps.xlib ]);
  so-bg-guard = pkgs.writeShellApplication {
    name = "so-bg-guard";
    runtimeInputs = [ pkgs.pipewire pkgs.wireplumber pkgs.systemd pkgs.coreutils ];
    text = ''
      exec ${python}/bin/python3 ${./bg_guard.py} "$@"
    '';
  };
in
{
  home.packages = [ so-bg-guard ];

  systemd.user.services.so-bg-guard = {
    Unit = {
      Description = "so-bg-guard: throttle, mute and anti-AFK for background Steam games";
      PartOf = [ "graphical-session.target" ];
      After = [ "graphical-session.target" ];
    };
    Service = {
      ExecStart = "${so-bg-guard}/bin/so-bg-guard";
      Restart = "always";
      RestartSec = 5;
      Environment = [
        "SO_BG_CPU_QUOTA=100%"
        "SO_BG_CPU_WEIGHT=10"
        "SO_BG_IO_WEIGHT=10"
        "SO_BG_MEMORY_HIGH=3G"
        "SO_BG_JITTER_MIN=30"
        "SO_BG_JITTER_MAX=90"
      ];
    };
    Install.WantedBy = [ "graphical-session.target" ];
  };
}
