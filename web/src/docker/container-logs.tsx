// A container's log: search, only errors, follow, its size and what to do
// about it. Its text is data from a program: always shown as text.

import * as React from "react"
import { SearchIcon } from "lucide-react"
import { toast } from "sonner"

import { UntrustedText } from "@/components/untrusted-text"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { size } from "@/docker/bits"
import { blocked, isUp, nameList, neededBy, settle } from "@/docker/container-actions"
import { GB, MB, MIN, type Container } from "@/docker/data"
import { endLog } from "@/docker/run-images"
import { changeContainer, useDocker } from "@/docker/store"
import { clockText, timeAgo } from "@/lib/format"
import { cn } from "@/lib/utils"

type Line = { id: number; at: number; level: "info" | "warn" | "error"; text: string }
type Said = [level: Line["level"], text: string]

const web: Said[] = [
  ["info", "GET /api/products?page=2 200 14ms"],
  ["info", "GET /api/cart 200 8ms"],
  ["info", "POST /api/orders 201 63ms"],
  ["warn", "slow query, 812ms: select * from orders where status = 'open'"],
  // What a visitor typed is in here too: it must stay plain text.
  ["info", "GET /search?q=<b>shoes</b><script>alert(1)</script> 200 21ms"],
  ["info", "GET /api/products/118 200 9ms"],
  ["error", "POST /api/payments 502: the payment service did not answer in 10s"],
  ["info", "signed in user=4182 token=[hidden]"],
]
const said: Record<string, Said[]> = {
  "shop-worker": [
    ["info", "worker starting, queue=orders"],
    ["info", "connecting to shop-redis:6379"],
    ["error", "panic: missing column \"shipped_at\" in table \"orders\""],
    ["error", "goroutine 1 [running]: main.loadOrders(0x14000122000) /app/cmd/worker/main.go:88"],
    ["error", "exit status 1"],
  ],
  "shop-postgres": [
    ["info", "LOG:  checkpoint starting: time"],
    ["info", "LOG:  checkpoint complete: wrote 42 buffers (0.3%)"],
    ["error", "ERROR:  column \"shipped_at\" does not exist at character 28"],
    ["info", "LOG:  automatic vacuum of table \"shop.public.orders\""],
  ],
  "analytics-clickhouse": [
    ["info", "<Information> MergeTreeBackgroundExecutor: merged 6 parts into 202612_1_884_5"],
    ["warn", "<Warning> MemoryTracker: background process uses 3.41 GiB"],
    ["info", "<Information> executeQuery: Read 1204811 rows, 96.12 MiB in 0.84 sec."],
  ],
  "media-minio": [
    ["info", "API: SYSTEM()"],
    ["error", "Error: health check failed: dial tcp 127.0.0.1:9000: connect: connection refused"],
    ["warn", "Waiting for all other servers to be online"],
  ],
}
const quiet: Said[] = [["info", "ready"], ["info", "health check ok"], ["info", "saved, nothing changed"]]
// One that ended at once said why, and nothing else.
const ended = (c: Container) => !!c.created && c.state === "stopped" && !!c.exit
const linesOf = (c: Container): Said[] => (ended(c) ? endLog(c.image) : undefined) ?? said[c.name] ?? (["shop-web", "shop-api"].includes(c.name) ? web : quiet)

function lineAt(c: Container, id: number, at: number): Line {
  const all = linesOf(c)
  const [level, text] = all[id % all.length]
  return { id, at, level, text }
}

// What Trim leaves.
const kept = 10 * MB

const inkOf: Record<Line["level"], string> = { info: "", warn: "text-warn-text", error: "text-bad-text" }

export function ContainerLogs({ c }: { c: Container }) {
  const s = useDocker()
  const why = blocked(s)
  const flows = !why && isUp(c)
  const id = React.useId()
  const [start] = React.useState(() => Date.now())
  const [query, setQuery] = React.useState("")
  const [errors, setErrors] = React.useState(false)
  const [follow, setFollow] = React.useState(true)
  const [asking, setAsking] = React.useState<"trim" | "limit">()
  const [lines, setLines] = React.useState<Line[]>(() => {
    const last = c.state === "stopped" ? c.since : start - (why ? 2 * MIN : 4_000)
    if (ended(c)) return linesOf(c).map((_, i) => lineAt(c, i, last))
    return Array.from({ length: 120 }, (_, i) => lineAt(c, i, last - (119 - i) * 7_300)).filter((l) => l.at >= (c.created ?? 0))
  })
  const box = React.useRef<HTMLDivElement>(null)

  React.useEffect(() => {
    if (!flows || !follow) return
    const t = window.setInterval(() => setLines((l) => [...l.slice(-400), lineAt(c, (l[l.length - 1]?.id ?? -1) + 1, Date.now())]), 2_500)
    return () => window.clearInterval(t)
  }, [c, flows, follow])

  const q = query.trim().toLowerCase()
  const shown = lines.filter((l) => (!errors || l.level === "error") && (!q || l.text.toLowerCase().includes(q)))
  const last = shown.length ? shown[shown.length - 1].id : 0
  React.useLayoutEffect(() => {
    const el = box.current
    if (follow && el) el.scrollTop = el.scrollHeight
  }, [last, follow, q, errors])

  const onScroll = () => {
    const el = box.current
    if (!el || !flows) return
    // Reading further up stops it, the end starts it again.
    const atEnd = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atEnd !== follow) setFollow(atEnd)
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        <div className="relative max-w-sm min-w-48 flex-1">
          <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search the log" className="pl-8" aria-label="Search the log" />
        </div>
        <div className="flex h-8 items-center gap-2">
          <Switch id={`${id}-errors`} checked={errors} onCheckedChange={setErrors} />
          <Label htmlFor={`${id}-errors`} className="font-normal">Only errors</Label>
        </div>
        <div className="flex h-8 items-center gap-2">
          <Switch id={`${id}-follow`} checked={flows && follow} disabled={!flows} onCheckedChange={setFollow} />
          <Label htmlFor={`${id}-follow`} className="font-normal">Follow new lines</Label>
        </div>
      </div>

      <div
        ref={box}
        onScroll={onScroll}
        role="log"
        aria-live="off"
        aria-label={`Log of ${c.name}, newest at the bottom`}
        tabIndex={0}
        className="h-[min(32rem,60vh)] overflow-y-auto rounded-lg bg-muted/40 p-3 font-mono text-xs leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {shown.map((l) => (
          <div key={l.id} className="flex gap-3">
            <span className="shrink-0 text-muted-foreground tabular-nums">{clockText(new Date(l.at).toISOString(), true)}</span>
            {l.level !== "info" && <span className="sr-only">{l.level}</span>}
            <span className={cn("min-w-0 wrap-anywhere whitespace-pre-wrap", inkOf[l.level])}>
              <UntrustedText text={l.text} />
            </span>
          </div>
        ))}
        {shown.length === 0 && <p className="font-sans text-sm text-muted-foreground">{lines.length === 0 ? "Nothing yet" : errors && !q ? "No errors in these lines" : "No line matches"}</p>}
        {!flows && <p className="mt-2 border-t pt-2 font-sans text-muted-foreground">{why ? `${why} These are the last known lines.` : c.state === "restarting" ? "It keeps ending and starting again." : `It stopped ${timeAgo(new Date(c.since).toISOString())}, so there are no new lines.`}</p>}
      </div>

      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <p className="min-w-0 flex-1 basis-56 text-muted-foreground">
          {size(c.logSize)} on disk, {c.logCap ? `kept under ${size(c.logCap)}` : "with no size limit"}. Passwords and keys that are recognised are hidden.
        </p>
        <div className="flex flex-wrap gap-2">
          {c.logSize > kept && (
            <Button variant="outline" disabled={!!why} title={why} onClick={() => setAsking("trim")}>
              Trim
            </Button>
          )}
          <Button variant="outline" disabled={!!why} title={why} onClick={() => setAsking("limit")}>
            {c.logCap ? "Change its limit" : "Limit its size"}
          </Button>
        </div>
      </div>

      <AlertDialog open={asking === "trim"} onOpenChange={(o) => !o && setAsking(undefined)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="wrap-anywhere">Trim the log of {c.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              Only the newest {size(kept)} stay, which frees {size(Math.max(0, c.logSize - kept))}. The older lines are gone for good. The container keeps running.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                toast.success(`Trimmed the log of ${c.name}`, { description: `Freed ${size(c.logSize - kept)}` })
                changeContainer(c.name, { logSize: kept })
                settle([c.name], ["logs"])
              }}
            >
              Trim it
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {asking === "limit" && <LogLimitDialog c={c} onMade={() => setLines([lineAt(c, 0, Date.now())])} onClose={() => setAsking(undefined)} />}
    </div>
  )
}

function LogLimitDialog({ c, onMade, onClose }: { c: Container; onMade: () => void; onClose: () => void }) {
  const { containers } = useDocker()
  const id = React.useId()
  const [mb, setMB] = React.useState(String(c.logCap ? Math.round(c.logCap / MB) : 50))
  const bytes = Number(mb) * MB
  const bad = !(bytes >= MB && bytes <= 10 * GB)
  const others = neededBy(containers, [c.name]).map((o) => o.name)
  const save = (e: React.FormEvent) => {
    e.preventDefault()
    if (bad) return
    changeContainer(c.name, { logCap: bytes, logSize: 12 * 1024, disk: 40 * 1024, ...(c.state !== "stopped" && { state: "running" as const, since: Date.now(), why: undefined, exit: undefined }) })
    settle([c.name], ["logs"])
    toast.success(`Made ${c.name} again`, { description: `Its log now stays under ${size(bytes)}` })
    onMade()
    onClose()
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form onSubmit={save} className="contents" noValidate>
          <DialogHeader>
            <DialogTitle className="pr-8 leading-snug wrap-anywhere">Limit the log of {c.name}</DialogTitle>
            <DialogDescription>Docker sets this only when it makes a container. So this one is made again, from the same image and with the same settings.</DialogDescription>
          </DialogHeader>
          <Field data-invalid={bad}>
            <FieldLabel htmlFor={`${id}-mb`}>Keep at most, in MB</FieldLabel>
            <Input id={`${id}-mb`} type="number" inputMode="numeric" min="1" step="any" value={mb} onChange={(e) => setMB(e.target.value)} aria-invalid={bad} className="max-w-40" />
            {bad ? <FieldError>Between 1 MB and 10 GB</FieldError> : <FieldDescription>The oldest lines go when it is full.</FieldDescription>}
          </Field>
          <div>
            <p className="font-medium">What that means</p>
            <ul className="mt-1.5 flex list-disc flex-col gap-1 pl-4 text-muted-foreground">
              {c.state !== "stopped" && <li>It stops for a few seconds.{others.length > 0 && ` ${nameList(others)} ${others.length === 1 ? "needs" : "need"} it and may fail meanwhile.`}</li>}
              <li>Its log until now and the {size(c.disk)} it wrote inside itself are gone for good.</li>
              <li>Volumes and folders of this Mac stay as they are.</li>
              {c.project && <li>Compose does not know about it: put the limit in the project&apos;s Compose file too, or it is lost the next time Compose makes the container.</li>}
            </ul>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={bad}>
              Make it again
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
