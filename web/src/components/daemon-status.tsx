import { EllipsisIcon, KeyboardIcon, LogOutIcon, MoonIcon, SunIcon } from "lucide-react"

import { useTheme } from "@/components/theme-provider"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem } from "@/components/ui/sidebar"
import type { Status } from "@/lib/api"
import { formatUptime, versionLabel } from "@/lib/format"
import { keysText, openShortcuts, useSingleKeys } from "@/lib/shortcuts"
import { pendingText } from "@/lib/update"
import type { Poll } from "@/lib/use-poll"
import { cn } from "@/lib/utils"

const menuId = "dashboard-menu"

// DaemonStatus is the sidebar footer: whether the daemon answers, and the
// dashboard's own menu, which opens upwards, as wide as the button (or as its
// words need, while the side panel is collapsed to icons).
export function DaemonStatus({ status, onSignOut }: { status: Poll<Status>; onSignOut: () => void }) {
  const { theme, setTheme } = useTheme()
  const [singleKeys] = useSingleKeys()
  const dark =
    theme === "dark" || (theme === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches)
  const up = status.data !== undefined && status.error === undefined
  const title = status.loading ? "Checking the daemon" : up ? "Daemon running" : "Daemon not answering"
  // While an installed update waits to restart, that is what it says.
  const pending = up ? pendingText(status.data?.update) : undefined
  const detail =
    pending ??
    (up && status.data ? `up ${formatUptime(status.data.uptime_seconds)} · ${versionLabel(status.data.version)}` : status.error?.message)

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton
              id={menuId}
              size="lg"
              className="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
            >
              <span className="flex aspect-square size-8 items-center justify-center rounded-lg bg-sidebar-accent">
                <span
                  className={cn(
                    "size-2 rounded-full",
                    status.loading ? "bg-status-unknown" : up ? "bg-status-up" : "bg-status-down"
                  )}
                />
              </span>
              <span className="grid flex-1 text-left text-sm leading-tight">
                <span className="truncate font-medium">{title}</span>
                <span className="truncate text-xs text-muted-foreground" title={pending}>
                  {detail}
                </span>
              </span>
              <EllipsisIcon className="ml-auto" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            className="w-(--radix-dropdown-menu-trigger-width) min-w-52"
            side="top"
            align="start"
            sideOffset={4}
          >
            {status.data && (
              <>
                <DropdownMenuLabel className="grid gap-0.5 font-normal">
                  <span className="text-xs text-muted-foreground">Workspace</span>
                  <span className="truncate font-mono text-xs">{status.data.workspace}</span>
                </DropdownMenuLabel>
                <DropdownMenuSeparator />
              </>
            )}
            <DropdownMenuGroup>
              <DropdownMenuItem onSelect={() => setTheme(dark ? "light" : "dark")}>
                {dark ? <SunIcon /> : <MoonIcon />}
                {dark ? "Light mode" : "Dark mode"}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => openShortcuts(document.getElementById(menuId))}>
                <KeyboardIcon />
                Keyboard shortcuts
                {singleKeys && <DropdownMenuShortcut aria-hidden>{keysText("help")}</DropdownMenuShortcut>}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={onSignOut}>
                <LogOutIcon />
                Lock dashboard
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
