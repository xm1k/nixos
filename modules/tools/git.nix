{ ... }:

{
  # Пишет ~/.config/git/config; ~/.gitconfig (safe) и /etc/gitconfig (креды) тоже читаются.
  programs.git = {
    enable = true;
    settings = {
      # По умолчанию — личная идентичность
      user = {
        name = "xm1k";
        email = "xmik2021@gmail.com";
      };
      # `git push` в новой ветке сам делает -u origin <ветка>
      push.autoSetupRemote = true;
    };
    # В ~/work — рабочая идентичность
    includes = [
      {
        condition = "gitdir:~/work/";
        contents.user = {
          name = "da.smirnov";
          email = "da.smirnov@yadro.com";
        };
      }
    ];
  };

  programs.bash.initExtra = ''
    # gcp [сообщение] — add -A, commit, push. Без сообщения откроется редактор.
    gcp() {
      git add -A || return
      if [ $# -gt 0 ]; then git commit -m "$*"; else git commit; fi || return
      git push
    }

    # gcap [сообщение] — add -A, commit --amend, push --force-with-lease.
    # Без сообщения текст коммита не меняется.
    gcap() {
      git add -A || return
      if [ $# -gt 0 ]; then git commit --amend -m "$*"; else git commit --amend --no-edit; fi || return
      git push --force-with-lease
    }

    # gjc — коммит по текущему jira-тикету: берёт ключ (jira cur) и название
    # (jira cur -l), спрашивает описание коммита, создаёт ветку
    # <KEY>-<описание-kebab-case>, коммитит всё и пушит с -u.
    gjc() {
      local ticket
      ticket=$(jira cur) || { echo "Нет тикета в In Progress (jira cur)"; return 1; }
      local title
      title=$(jira cur -l) || { echo "Не удалось получить название тикета"; return 1; }
      echo "Тикет: $title"
      printf "Описание коммита: "
      read -r msg
      [ -n "$msg" ] || { echo "Пустое описание"; return 1; }
      local slug
      slug=$(printf '%s' "$msg" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9а-яё]+/-/g; s/^-+//; s/-+$//')
      local branch="''${ticket}-''${slug}"
      git checkout -b "$branch" || return
      git add -A || return
      git commit -m "$msg" || return
      git push -u origin "$branch"
    }
  '';

  # Частые опечатки (по activity-report)
  programs.bash.shellAliases = {
    jria = "jira";
    jrai = "jira";
    cear = "clear";
    claer = "clear";
    clera = "clear";
    gti = "git";
    got = "git";
    nivm = "nvim";
    nvmi = "nvim";
    vnim = "nvim";
  };
}
