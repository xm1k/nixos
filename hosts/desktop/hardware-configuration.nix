{ config, lib, pkgs, modulesPath, ... }:

{
  imports = [
    (modulesPath + "/installer/scan/not-detected.nix")
  ];

  boot.initrd.availableKernelModules = [ "xhci_pci" "nvme" "usb_storage" "usbhid" "sd_mod" ];
  boot.initrd.kernelModules = [ ];
  boot.kernelModules = [ "kvm-amd" ];
  boot.extraModulePackages = [ ];

  nixpkgs.hostPlatform = lib.mkDefault "x86_64-linux";
  hardware.cpu.amd.updateMicrocode = lib.mkDefault config.hardware.enableRedistributableFirmware;

  services.xserver.videoDrivers = ["amdgpu"];
  
  hardware.graphics = {
    enable = true;
    enable32Bit = true;
  };

  # Диагностика и мониторинг AMD/Vulkan. Сам драйвер предоставляет Mesa/RADV,
  # отдельный проприетарный драйвер для RX 9070 XT не нужен.
  environment.systemPackages = with pkgs; [
    pciutils
    vulkan-tools
    mesa-demos
    radeontop
    # ROCm/HIP для вычислений и локального inference на RX 9070 XT.
    rocmPackages.rocminfo
    rocmPackages.amdsmi
    llama-cpp-rocm
    ollama-rocm
  ];

  hardware.bluetooth = {
    enable = true;
    powerOnBoot = true;
    settings.General = {
      Enable = "Source,Sinc,Media,Socket";
      Experimental = true;
    };
  };

  users.users.xm1k.extraGroups = [ "video" "render" ];

  security.wrappers = {
    gpu-screen-recorder = {
      owner = "root";
      group = "root";
      capabilities = "cap_sys_admin,cap_sys_nice+ep";
      source = "${pkgs.gpu-screen-recorder}/bin/gpu-screen-recorder";
    };
    gsr-kms-server = {
      owner = "root";
      group = "root";
      capabilities = "cap_sys_admin+ep";
      source = "${pkgs.gpu-screen-recorder}/bin/gsr-kms-server";
    };
  };
}
