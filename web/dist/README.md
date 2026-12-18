# web/dist

`bun run build` (in `web/`) writes the dashboard to `dist/app/`, which `web/embed.go` embeds into the ferrybox
binary. `dist/app/` is not committed; without it the binary serves a page that says how to build the dashboard.
