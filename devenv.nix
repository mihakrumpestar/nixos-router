{ pkgs, ... }:
{
  packages = with pkgs; [
    actionlint
    deadnix
    git
    gitleaks
    go-task
    go
    nixfmt
    oxlint
    shellcheck
    statix
  ];

  git-hooks.hooks.ci = {
    enable = true;
    entry = "task ci";
    language = "system";
    pass_filenames = false;
  };
}
