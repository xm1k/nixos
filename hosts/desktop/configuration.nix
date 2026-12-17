{ config, lib, pkgs, inputs, ... }:

{	

  imports =
    [
      ./hardware-configuration.nix
      ../../modules/games/desktop.nix
    ];

  networking.hostName = "desktop";

  # AULA F75 Max (донгл 05AC:024F) притворяется Apple-клавиатурой, и hid_apple
  # в режиме auto (fnmode=3) подменяет F11/F12 на громкость.
  # fnmode=2 — F1-F12 работают как F-клавиши, мультимедиа — через Fn.
  boot.extraModprobeConfig = "options hid_apple fnmode=2";

  virtualisation.podman = {
    enable = true;
    dockerCompat = true;
  };


}


