import type { ServerResponse } from "node:http"
import { resolve } from "node:path"
import { defineConfig, mergeConfig, type Connect, type Plugin } from "vite"

import base from "./vite.config.ts"

// The redesign's mockup (T-93), started by dev/mockup.ts. /night is the
// mockup's own page (mockup.html, src/mockup), and so are the addresses of
// the rounds before; every other path is today's dashboard, so the two can be
// compared on one server. Today's starts at /, which here is the mockup's, so
// /today opens it.
// `vite build` uses vite.config.ts and never sees any of this.
const ours = /^\/(?:$|(?:ledger|night|workspace|about|directions|a|b)(?:\/|$))/

function pages(): Plugin {
  return {
    name: "ferrybox-mockup-pages",
    configureServer(server) {
      server.middlewares.use((req: Connect.IncomingMessage, _res: ServerResponse, next: Connect.NextFunction) => {
        const [path, search] = (req.url ?? "/").split("?")
        if (req.headers.accept?.includes("text/html") && ours.test(path)) req.url = "/mockup.html" + (search ? `?${search}` : "")
        next()
      })
    },
    transformIndexHtml: {
      order: "pre",
      handler(html, ctx) {
        if (!ctx.path.startsWith("/index.html") && ctx.path !== "/today") return html
        return html
          .replace("<body>", `<body><script>if(location.pathname==="/today")history.replaceState(null,"","/"+location.search)</script>`)
          .replace(
            "</body>",
            `<a href="/night" onclick="this.href='/night'+(location.pathname==='/'?'':location.pathname)+location.search" style="position:fixed;right:12px;bottom:12px;z-index:60;background:#12333b;color:#fff;font:500 13px/1 system-ui;padding:10px 12px;border-radius:6px">Today's dashboard. Back to the mockup</a></body>`
          )
      },
    },
  }
}

export default mergeConfig(base, defineConfig({
    plugins: [pages()],
    // The same router, but it knows /night: see the file.
    resolve: { alias: { "@/lib/router": resolve(import.meta.dirname, "src/mockup/router.tsx") } },
  }))
