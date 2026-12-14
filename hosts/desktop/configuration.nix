{ config, lib, pkgs, inputs, ... }:

{	

  imports =
    [
      ./hardware-configuration.nix
      ../../modules/games/desktop.nix
    ];

  networking.hostName = "desktop";

  virtualisation.podman = {
    enable = true;
    dockerCompat = true;
  };


}


