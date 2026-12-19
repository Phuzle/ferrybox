import { resolve } from "node:path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig } from "vite"

// https://vite.dev/config/
// The daemon's dashboard address; `bun run dev` proxies /v1 to it. The
// default is a development build's (namespace ferrybox-dev, port 7419),
// never the installed ferrybox's 7319.
const api = process.env.FERRYBOX_API ?? "http://127.0.0.1:7419"

export default defineConfig({
  plugins: [react(), tailwindcss()],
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
