import { PlusIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { forwardHref } from "@/lib/links"

import { SignInButton, TunnelSwitch } from "../actions"
import { Failed } from "../bits"
import { useOpen } from "../dialogs"
import { anyLoading, byTone, firstError, signInOf, span, tunnelList, tunnelTarget, tunnelTone, tunnelWords, useWorld } from "../world"
import { act, Cell, Line, List, more, Nothing, Reading, RowLink, wide, Word } from "./parts"
import { Page } from "./shell"

export function TunnelsScreen() {
  const w = useWorld()
  const open = useOpen()
  const error = firstError(w.tunnels)
  const list = tunnelList(w).map((f) => ({ f, tone: tunnelTone(f), target: tunnelTarget(f) })).sort(byTone)
  return (
    <Page title="Tunnels" actions={<Button className={act} onClick={() => open({ kind: "tunnel" })}><PlusIcon data-icon="inline-start" />New tunnel</Button>}>
      {error ? <Failed what="tunnels" error={error} /> : anyLoading(w.tunnels) ? <Reading what="tunnels" /> : list.length === 0 ? <Nothing>No tunnels yet</Nothing> : (
        <List label="Tunnels" head={[{ name: "State" }, { name: "Port" }, { name: "Leads to", className: "max-sm:hidden" }, { name: "Through", className: "max-lg:hidden" }, { name: "Open for", className: "text-right max-md:hidden" }, { name: "On or off", hidden: true }]}>
          {list.map(({ f, tone, target }) => {
            const signIn = f.state === "needs-aws-sign-in" ? signInOf(w, f.awsProfile ?? f.host) : undefined
            return (
              <Line key={f.id}>
                <Cell><Word tone={tone}>{tunnelWords(f, w.now).replace(/ for .*/, "")}</Word></Cell>
                <Cell>
                  <RowLink to={forwardHref(f)}>{f.bindPort}</RowLink>
                  <span className="block max-w-32 truncate text-[12px] text-muted-foreground sm:hidden">{target.name}</span>
                </Cell>
                <Cell className="max-sm:hidden">{target.name}<span className="text-muted-foreground">:{target.port}</span></Cell>
                <Cell className={wide.lg}>{target.via}</Cell>
                <Cell className={`text-right ${wide.md}`}>{tone === "ok" && f.since ? span(w.now - Date.parse(f.since)) : ""}</Cell>
                <Cell className="text-right"><span className="relative z-[1] inline-flex items-center gap-3 align-middle">{signIn && <SignInButton session={signIn.session.name} variant="outline" className={`${more} h-7 max-sm:hidden`} />}<TunnelSwitch f={f} /></span></Cell>
              </Line>
            )
          })}
        </List>
      )}
    </Page>
  )
}
