# dotfiles/

Everything here is symlinked into `$HOME` by `stow --adopt`, so anything the
owning application writes back to these files lands in the repo.

Keep only static files: written once by provisioning, never rewritten
afterwards. A file the application updates at runtime — playback history,
window geometry, recent files, MIME associations managed by the desktop — does
not belong here. Adopting it commits one machine's state, and stow then fights
the application on every run.

To ship such a file anyway, copy it from `config/` instead of stowing it; see
`roles/desktop/tasks/app_configs.yml` for the Haruna example.
