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

  # Локальный OpenAI-compatible endpoint для inference через ROCm.
  services.ollama = {
    enable = true;
    package = pkgs.ollama-rocm;
    host = "127.0.0.1";
    port = 11434;
  };

  # Локальный coding harness. Запускать `local-aider` из корня Git-репозитория.
  environment.systemPackages = with pkgs; [
    aider-chat
    (writeShellApplication {
      name = "local-aider";
      runtimeInputs = [ aider-chat git ];
      text = ''
        export OLLAMA_API_BASE="''${OLLAMA_API_BASE:-http://127.0.0.1:11434}"
        ignore_file="$(mktemp)"
        trap 'rm -f "$ignore_file"' EXIT
        cat > "$ignore_file" <<'EOF'
        **/vendor/**
        **/node_modules/**
        **/dist/**
        **/build/**
        **/.git/**
        **/static/*.min.js
        **/*.map
        EOF
        exec aider \
          --model "''${AIDER_MODEL:-ollama_chat/qwen2.5-coder:14b}" \
          --edit-format diff \
          --no-auto-commits \
          --subtree-only \
          --map-tokens 1024 \
          --aiderignore "$ignore_file" \
          "$@"
      '';
    })
  ];


}


