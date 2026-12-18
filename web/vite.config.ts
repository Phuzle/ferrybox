import { resolve } from "node:path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig } from "vite"

// https://vite.dev/config/
// The daemon's dashboard address; `bun run dev` proxies /v1 to it.
const api = process.env.FERRYBOX_API ?? "http://127.0.0.1:7319"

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
