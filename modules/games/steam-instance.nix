{ pkgs, ... }:

# steam-instance <id> — изолированный экземпляр Steam: свой HOME, свой D-Bus,
# свой /dev/shm (там лежит ValveIPCSharedObj-Steam — через него клиенты видят
# игры, запущенные друг другом, и блокируют повторный запуск).
# Несколько экземпляров работают параллельно без конфликтов lock/pipe-файлов.
#   steam-instance 1        — на текущем дисплее (удобно для первого логина)
#   steam-instance -x 2     — на виртуальном Xvfb-дисплее :102 (без окна)
# Данные: $STEAM_INSTANCES_DIR (по умолчанию ~/steam-instances/instance-<id>)
let
  steam-instance = pkgs.writeShellApplication {
    name = "steam-instance";
    runtimeInputs = [ pkgs.xorg.xorgserver pkgs.util-linux pkgs.coreutils ];
    text = ''
      headless=0
      if [ "''${1:-}" = "-x" ]; then headless=1; shift; fi
      id="''${1:?usage: steam-instance [-x] <id> [steam args...]}"; shift
      case "$id" in (*[!0-9]*) echo "id должен быть числом" >&2; exit 1;; esac

      base="''${STEAM_INSTANCES_DIR:-$HOME/steam-instances}"
      ihome="$base/instance-$id"
      # compatdata — отдельный Proton-префикс экземпляра (STEAM_COMPAT_DATA_PATH=$HOME/compatdata).
      # Proton сам каталог не создаёт и падает на pfx.lock, поэтому создаём заранее.
      mkdir -p "$ihome" "$ihome/compatdata"

      # Защита от двойного запуска одного и того же экземпляра
      exec 9>"$ihome/.instance.lock"
      if ! flock -n 9; then echo "экземпляр $id уже запущен" >&2; exit 1; fi

      if [ "$headless" = 1 ]; then
        dnum=$((100 + id))
        if [ -e "/tmp/.X$dnum-lock" ]; then echo "дисплей :$dnum занят" >&2; exit 1; fi
        Xvfb ":$dnum" -screen 0 "''${RES:-1920x1080x24}" -nolisten tcp 9>&- &
        xvfb_pid=$!
        trap 'kill "$xvfb_pid" 2>/dev/null || true' EXIT
        for _ in $(seq 50); do [ -e "/tmp/.X11-unix/X$dnum" ] && break; sleep 0.1; done
        disp=":$dnum"
      else
        disp="''${DISPLAY:?DISPLAY не задан}"
      fi

      echo "steam-instance $id: HOME=$ihome DISPLAY=$disp"
      env -i \
        HOME="$ihome" USER="$USER" LOGNAME="$USER" \
        DISPLAY="$disp" \
        XDG_RUNTIME_DIR="''${XDG_RUNTIME_DIR:-}" \
        LANG="''${LANG:-C.UTF-8}" \
        PATH="/run/wrappers/bin:/run/current-system/sw/bin" \
        ${pkgs.bubblewrap}/bin/bwrap \
          --dev-bind / / \
          --tmpfs /dev/shm \
          --die-with-parent \
          -- ${pkgs.dbus}/bin/dbus-run-session -- steam "$@"
    '';
  };
in
{
  environment.systemPackages = [ steam-instance ];
}
