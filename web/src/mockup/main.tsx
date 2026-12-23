import { StrictMode } from "react"
import { createRoot } from "react-dom/client"

import { ThemeProvider } from "@/components/theme-provider"
import { TooltipProvider } from "@/components/ui/tooltip"

import "./mockup.css"
import { App } from "./app"
import { aboutPath } from "./route"

if (new URLSearchParams(window.location.search).has("bare")) document.documentElement.dataset.bare = ""
// ?theme= in the address wins over what this browser showed last.
const theme = new URLSearchParams(window.location.search).get("theme")
if (theme === "dark" || theme === "light") localStorage.setItem("theme", theme)
// "/", and the addresses of the first round.
if (/^\/(?:$|directions|[ab](?:\/|$))/.test(window.location.pathname)) window.history.replaceState(null, "", aboutPath + window.location.search)

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <TooltipProvider>
        <App />
      </TooltipProvider>
    </ThemeProvider>
  </StrictMode>
)
