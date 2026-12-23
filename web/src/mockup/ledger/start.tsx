import { ArchiveIcon, CableIcon, ServerIcon } from "lucide-react"

import { Button } from "@/components/ui/button"

import { useOpen } from "../dialogs"
import { to, useGo } from "../route"
import { btn, Grid, Panel } from "./parts"

/** Start is Home before there is anything: the three things to do. */
export function Start() {
  const open = useOpen()
  const go = useGo()
  const steps = [
    { n: 1, title: "Add a server", text: "Its name and address.", icon: ServerIcon, label: "Add server", run: () => open({ kind: "server" }) },
    { n: 2, title: "Open a tunnel", text: "A port there, on this Mac.", icon: CableIcon, label: "New tunnel", run: () => open({ kind: "tunnel" }) },
    { n: 3, title: "Keep a backup", text: "On this Mac, every night.", icon: ArchiveIcon, label: "Set up", run: () => go(to.proposed("set-up")) },
  ]
  return (
    <Grid>
      {steps.map((s, i) => (
        <Panel key={s.n} className="gap-1 py-7 lg:col-span-4">
          <span className="mb-4 font-mono text-[40px] leading-none tracking-[-0.06em] text-muted-foreground">{s.n}</span>
          <h2 className="flex items-center gap-2 text-[15px] font-semibold"><s.icon className="size-4" strokeWidth={1.75} aria-hidden />{s.title}</h2>
          <p className="text-[13px] text-muted-foreground">{s.text}</p>
          <Button variant={i ? "outline" : "default"} className={i ? `${btn} mt-4 h-8 self-start px-3` : "mt-4 self-start rounded-[5px] px-3 text-[12px]"} onClick={s.run}>{s.label}</Button>
        </Panel>
      ))}
    </Grid>
  )
}
