{ pkgs, lib, ... }:

# Пользовательские gaming-инструменты (home-manager). Системная часть gaming —
# в modules/games/desktop.nix (импортируется только на хосте desktop).
{
  imports = [ ./bg-guard ];   # so-bg-guard: урезание/мьют/анти-AFK фоновых игр

  home.packages = with pkgs; [
    mangohud
    protonup-qt
    lutris
    gamescope          # CLI-запуск игр в gamescope
  ];

  # Конфиг MangoHud: активный оверлей с основными метриками.
  xdg.configFile."MangoHud/MangoHud.conf" = {
    text = ''
      fps_limit=0
      vsync=0
      enable_hud=1
      hud_compact=1
      font_size=14
      background_alpha=0.2
      fps,ram,vram,cpu_temp,gpu_temp,core_load,gpu_load,gpu_power,cpu_power,frame_times
    '';
  };
}