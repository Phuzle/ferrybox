import { StrictMode } from "react"
import { createRoot } from "react-dom/client"

import { ThemeProvider } from "@/components/theme-provider"
import { TooltipProvider } from "@/components/ui/tooltip"

import "./mockup.css"
import { App } from "./app"
import { base, isInside, to } from "./route"

const root = document.documentElement
root.dataset.look = "night"
const asked = new URLSearchParams(window.location.search)
if (asked.has("bare")) root.dataset.bare = ""
// ?theme= in the address wins over what this browser showed last.
const theme = asked.get("theme")
if (theme === "dark" || theme === "light") localStorage.setItem("theme", theme)

// "/", and the addresses of the rounds before.
const { pathname, search } = window.location
const [, , area, name] = pathname.split("/")
const moved: Record<string, string> = { servers: to.servers, backups: to.backups }
if (moved[area]) window.history.replaceState(null, "", `${base}${moved[area]}${name ? `/${name}` : ""}${search}`)
else if (!isInside(pathname)) window.history.replaceState(null, "", base + search)

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <TooltipProvider>
        <App />
      </TooltipProvider>
    </ThemeProvider>
  </StrictMode>
)
