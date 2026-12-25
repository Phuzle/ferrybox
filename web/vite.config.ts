import { readFile } from "node:fs/promises"
import { resolve } from "node:path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig, type Plugin } from "vite"

import { guideHead } from "./src/lib/markdown.ts"

// https://vite.dev/config/
// The daemon's dashboard address; `bun run dev` proxies /v1 to it. The
// default is a development build's (namespace ferrybox-dev, port 7419),
// never the installed ferrybox's 7319.
const api = process.env.FERRYBOX_API ?? "http://127.0.0.1:7419"

// guideHeads makes "x.md?guide-head" a guide's title and headings alone, so
// the command box finds a guide without reading it (src/lib/guide-files.ts).
const guideHeads: Plugin = {
  name: "guide-heads",
  enforce: "pre",
  async load(id) {
    if (!id.endsWith(".md?guide-head")) return
    const file = id.slice(0, -"?guide-head".length)
    this.addWatchFile(file)
    return `export default ${JSON.stringify(guideHead(await readFile(file, "utf8")))}`
  },
}

export default defineConfig({
  plugins: [guideHeads, react(), tailwindcss()],
  build: {
    // web/embed.go embeds dist/app into the ferrybox binary.
    outDir: "dist/app",
    emptyOutDir: true,
  },
  server: {
    proxy: { "/v1": { target: api } },
  },
  resolve: {
    alias: {
      "@": resolve(import.meta.dirname, "./src"),
    },
  },
})
