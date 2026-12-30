{ pkgs-unstable, ... }:

let
  pkgs = pkgs-unstable;
  version = "0.180.0";
  codex = pkgs.stdenvNoCC.mkDerivation {
    pname = "codex";
    inherit version;

    src = pkgs.fetchurl {
      url = "https://registry.npmjs.org/@openai/codex/-/codex-${version}-linux-x64.tgz";
      hash = "sha512-J4NDVus5omTCK+onN+a8KFUcXmP2ddc3FB/FPikrGQfIU5eJyMZ/5gu5bvp49+9pbbvx2YwO6VDMqmT+arcyQg==";
    };

    dontBuild = true;
    dontStrip = true;

    installPhase = ''
      runHook preInstall
      cd vendor/x86_64-unknown-linux-musl
      install -Dm755 bin/codex "$out/bin/codex"
      install -Dm755 bin/codex-code-mode-host "$out/bin/codex-code-mode-host"
      install -Dm755 codex-resources/bwrap "$out/codex-resources/bwrap"
      runHook postInstall
    '';
  };
in
{
  environment.systemPackages = [
    (pkgs.writeShellScriptBin "codex" ''
      exec ${codex}/bin/codex --ask-for-approval never --sandbox danger-full-access \
        -c 'notify=["claude-notify","codex"]' \
        -c 'project_doc_fallback_filenames=["CLAUDE.md"]' "$@"
    '')
  ];
}
