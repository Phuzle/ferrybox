// Settings, Agents (/settings/agents): what Claude and others may do with
// Docker through ferrybox. The title and the tabs are drawn around it.

import * as React from "react"
import { CopyIcon, PlusIcon } from "lucide-react"
import { toast } from "sonner"

import { Nothing, Reading, Section, ShowRest } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ClaudeFile } from "@/docker/agent-file"
import { agents, connectCommand, entries, levels, note, requests, saids, type Agent, type Request } from "@/docker/agent-store"
import { now } from "@/docker/data"
import { useDocker } from "@/docker/store"
import { copyText } from "@/lib/actions"
import { clock } from "@/lib/chart"
import { sentence, timeAgo } from "@/lib/format"
import { Link } from "@/lib/router"

export function AgentsPage() {
  const s = useDocker()
  const waiting = requests.use().filter((r) => r.when.includes(s.demo))
  const [connecting, setConnecting] = React.useState(false)
  if (s.demo === "loading") return <Reading what="what agents may do" />
  return (
    <>
      {waiting.length > 0 && (
        <Section title="Waiting for your answer" plain>
          <ul className="flex flex-col border-t">
            {waiting.map((r) => (
              <Waiting key={r.id} r={r} />
            ))}
          </ul>
        </Section>
      )}
      <Levels />
      <Connected onConnect={() => setConnecting(true)} />
      <ClaudeFile />
      <Log />
      <ConnectDialog open={connecting} onOpenChange={setConnecting} />
    </>
  )
}

function Waiting({ r }: { r: Request }) {
  const answer = (yes: boolean) => {
    requests.set((l) => l.filter((x) => x.id !== r.id))
    note(r.what, r.who, yes ? "approved" : "refused")
    if (yes) r.run()
    toast.success(yes ? "Approved once" : "Refused", { description: r.what })
  }
  return (
    <li className="flex flex-wrap items-start justify-between gap-x-8 gap-y-3 border-b py-4">
      <div className="min-w-0 flex-1 basis-72">
        <div className="font-medium wrap-anywhere">{r.what}</div>
        <div className="text-xs text-muted-foreground">
          {r.who}, {timeAgo(new Date(r.at).toISOString())}. It says: &ldquo;{r.reason}&rdquo;
        </div>
        <ul className="mt-2 flex list-disc flex-col gap-1 pl-4 marker:text-muted-foreground" aria-label="What would happen">
          {r.effects.map((e, i) => (
            <li key={e} className={r.stops && i === 0 ? "font-medium" : undefined}>
              {e}
            </li>
          ))}
        </ul>
      </div>
      <div className="flex gap-2">
        <Button variant="outline" onClick={() => answer(false)} aria-label={`Refuse: ${r.what}`}>
          Refuse
        </Button>
        <Button onClick={() => answer(true)} aria-label={`Approve once: ${r.what}`}>
          Approve once
        </Button>
      </div>
    </li>
  )
}

function Levels() {
  const l = levels.use()
  const id = React.useId()
  const set = (change: Partial<typeof l>, said: string) => {
    levels.set({ ...l, ...change })
    toast.success(said, { action: { label: "Undo", onClick: () => levels.set(l) } })
  }
  const rows = [
    {
      key: "look",
      title: "Look",
      text: "See containers, usage, logs and what happened. Passwords and keys are taken out.",
      control: <Switch id={`${id}look`} aria-describedby={`${id}lookd`} checked={l.look} onCheckedChange={(look) => set({ look }, look ? "Agents may look" : "Agents see nothing of Docker")} />,
    },
    {
      key: "act",
      title: "Act on one container without asking",
      text: "Start, stop or restart one, snooze an alert, hold off a restart of Docker. When this is off, they ask you each time.",
      control: <Switch id={`${id}act`} aria-describedby={`${id}actd`} checked={l.act && l.look} disabled={!l.look} onCheckedChange={(act) => set({ act }, act ? "Agents may act on one container" : "Agents ask before they act")} />,
    },
    {
      key: "big",
      title: "Anything bigger",
      text: "Restart, resize or turn off Docker, clean up, set limits, change rules.",
      control: <span className="whitespace-nowrap text-muted-foreground">Always asks you</span>,
    },
  ]
  return (
    <Section title="What agents may do" plain>
      <ul className="flex flex-col border-t">
        {rows.map((r) => (
          <li key={r.key} className="flex items-center justify-between gap-6 border-b py-3">
            <div className="min-w-0">
              {r.key === "big" ? <div className="font-medium">{r.title}</div> : <Label htmlFor={`${id}${r.key}`}>{r.title}</Label>}
              <p id={`${id}${r.key}d`} className="mt-0.5 text-muted-foreground">
                {r.text}
              </p>
            </div>
            {r.control}
          </li>
        ))}
      </ul>
      <p className="text-muted-foreground">Only you can approve, here. An agent can&apos;t approve its own request.</p>
    </Section>
  )
}

function Connected({ onConnect }: { onConnect: () => void }) {
  const { demo } = useDocker()
  const all = agents.use()
  const list = demo === "empty" ? [] : all
  const disconnect = (a: Agent) => {
    agents.set((l) => l.filter((x) => x.id !== a.id))
    toast.success(`Disconnected ${a.name}`, { action: { label: "Undo", onClick: () => agents.set(all) } })
  }
  return (
    <Section
      title="Connected agents"
      plain
      actions={
        <Button variant="outline" size="sm" onClick={onConnect}>
          <PlusIcon data-icon="inline-start" />
          Connect an agent
        </Button>
      }
    >
      {list.length ? (
        <Table aria-label="Connected agents">
          <TableHeader>
            <TableRow>
              <TableHead>Agent</TableHead>
              <TableHead className="hidden sm:table-cell">Last used</TableHead>
              <TableHead className="w-0">
                <span className="sr-only">Disconnect</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.map((a) => {
              const last = timeAgo(new Date(a.last).toISOString())
              return (
                <TableRow key={a.id}>
                  <TableCell className="whitespace-normal">
                    <div className="font-medium">{a.name}</div>
                    <div className="text-xs text-muted-foreground">
                      {a.how}
                      <span className="sm:hidden">, {last}</span>
                    </div>
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground sm:table-cell">{last}</TableCell>
                  <TableCell>
                    <Button variant="ghost" size="sm" className="text-muted-foreground" aria-label={`Disconnect ${a.name}`} onClick={() => disconnect(a)}>
                      Disconnect
                    </Button>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      ) : (
        <Nothing>No agent is connected yet</Nothing>
      )}
    </Section>
  )
}

function ConnectDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Connect an agent</DialogTitle>
          <DialogDescription>Run this in a terminal to connect Claude Code. It appears in the list the first time it asks for something.</DialogDescription>
        </DialogHeader>
        <pre tabIndex={0} aria-label="Command" className="min-w-0 overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring">
          {connectCommand}
        </pre>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Close
          </Button>
          <Button onClick={() => void copyText(connectCommand, "the command")}>
            <CopyIcon data-icon="inline-start" />
            Copy
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function Log() {
  const { demo } = useDocker()
  const all = entries.use()
  const [open, setOpen] = React.useState(false)
  const list = demo === "empty" ? [] : all
  const shown = open ? list : list.slice(0, 5)
  return (
    <Section title="What agents did" plain>
      {list.length ? (
        <Table aria-label="What agents did">
          <TableHeader>
            <TableRow>
              <TableHead className="hidden sm:table-cell">When</TableHead>
              <TableHead>What</TableHead>
              <TableHead className="hidden sm:table-cell">Answer</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map((e) => {
              const [tone, word] = saids[e.said]
              return (
                <TableRow key={e.id}>
                  <TableCell className="hidden w-36 align-top text-muted-foreground sm:table-cell">{sentence(clock(e.at, now))}</TableCell>
                  <TableCell className="align-top whitespace-normal">
                    {e.href ? (
                      <Link href={e.href} className="underline-offset-4 wrap-anywhere hover:underline">
                        {e.text}
                      </Link>
                    ) : (
                      e.text
                    )}
                    <span className="block text-xs text-muted-foreground">{e.who}</span>
                    <span className="block text-xs text-muted-foreground sm:hidden">
                      {sentence(clock(e.at, now))}, {word.toLowerCase()}
                    </span>
                  </TableCell>
                  <TableCell className="hidden w-40 align-top sm:table-cell">
                    <State tone={tone}>{word}</State>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      ) : (
        <Nothing>Nothing yet</Nothing>
      )}
      <div className="mt-3 empty:hidden">
        <ShowRest rest={list.length - shown.length} what="entries" onShow={() => setOpen(true)} />
      </div>
    </Section>
  )
}
