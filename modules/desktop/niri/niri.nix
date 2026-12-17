{ config, pkgs, lib, ... }:

let
  # Изменяемая раскладка мониторов, её пишет `mon save` (modules/tools/mon).
  outputsKdl = "${config.xdg.configHome}/niri/outputs.kdl";
  outputsStub = pkgs.writeText "niri-outputs.kdl" "// Пусто — используется config.kdl. Заполняется `mon save`.\n";
in
{
  imports = [./cursor.nix];

  home.packages = with pkgs; [
		xwayland
		xwayland-satellite
		xorg.xhost
		swww
  ];
  
  home.file.".config/niri/config.kdl" = {
    text = builtins.readFile ./config.kdl + ''

      // Раскладка мониторов из `mon save` (должна быть последней).
      include "${outputsKdl}"
    '';
    force = true;
  };

  # include на несуществующий файл ломает конфиг — создаём заготовку до линковки.
  home.activation.niriOutputs = lib.hm.dag.entryBetween [ "linkGeneration" ] [ "writeBoundary" ] ''
    if [ ! -e "${outputsKdl}" ]; then
      run mkdir -p "$(dirname "${outputsKdl}")"
      run cp ${outputsStub} "${outputsKdl}"
      run chmod 644 "${outputsKdl}"
    fi
  '';

}
