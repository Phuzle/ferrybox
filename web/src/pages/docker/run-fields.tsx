// The lists of the "Run a container" form: ports, values, storage.

import * as React from "react"
import { ArrowRightIcon, PlusIcon, XIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field, FieldContent, FieldDescription, FieldError, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { nameList } from "@/lib/docker"
import { freePort, insideOf, rowId, takenBy, volumesOf, volumeUsers, type Draft, type EnvRow, type Filled, type Here, type MountRow, type PortRow } from "@/lib/docker-run-draft"
import { isSecret, readEnvText } from "@/lib/docker-run-env"
import { plural } from "@/lib/format"
import { pageAt, placeName } from "@/lib/docker-place"
import { cn } from "@/lib/utils"

export type RunForm = {
  id: string
  d: Filled
  here: Here
  set: (change: Partial<Draft>) => void
  // What to say about a field now, if anything.
  problem: (key: string) => string | undefined
  // One has been in this field.
  leave: (key: string) => void
  focus: (key: string) => void
}

const isUdp = (p: PortRow) => !!insideOf(p.inside)?.udp

function Cell({ f, k, className, ...props }: { f: RunForm; k: string } & React.ComponentProps<"input">) {
  const bad = !!f.problem(k)
  return (
    <Input
      id={`${f.id}-${k}`}
      autoComplete="off"
      autoCapitalize="none"
      spellCheck={false}
      aria-invalid={bad || undefined}
      aria-describedby={bad ? `${f.id}-${k}-error` : undefined}
      onBlur={() => f.leave(k)}
      className={className}
      {...props}
    />
  )
}

function Errors({ f, keys }: { f: RunForm; keys: string[] }) {
  return keys.map((k) => {
    const text = f.problem(k)
    return text ? <FieldError key={k} id={`${f.id}-${k}-error`}>{text}</FieldError> : null
  })
}

function Remove({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Button type="button" variant="ghost" size="icon-sm" className="text-muted-foreground" aria-label={label} onClick={onClick}>
      <XIcon />
    </Button>
  )
}

function Add({ f, k, onClick, children }: { f: RunForm; k: string; onClick: () => void; children: React.ReactNode }) {
  return (
    <Button id={`${f.id}-${k}`} type="button" variant="ghost" size="sm" className="text-muted-foreground" onClick={onClick}>
      <PlusIcon data-icon="inline-start" />
      {children}
    </Button>
  )
}

const pair = "grid grid-cols-[minmax(0,1fr)_1rem_minmax(0,1fr)_1.75rem] items-center gap-x-2"
const arrow = <ArrowRightIcon aria-hidden className="size-4 text-muted-foreground" />

// ---- ports

export function Ports({ f, none }: { f: RunForm; none: string }) {
  const { d, here, set } = f
  const change = (id: string, c: Partial<PortRow>) => set({ ports: d.ports.map((p) => (p.id === id ? { ...p, ...c } : p)) })
  const add = () => {
    const row = { id: rowId(), host: "", inside: "" }
    set({ ports: [...d.ports, row] })
    f.focus(`${row.id}-host`)
  }
  const remove = (id: string) => {
    set({ ports: d.ports.filter((p) => p.id !== id) })
    f.focus("add-port")
  }
  return (
    <FieldSet className="min-w-0 gap-2">
      <FieldLegend variant="label">Ports</FieldLegend>
      {d.ports.length === 0 ? (
        <FieldDescription>{none}</FieldDescription>
      ) : (
        <div aria-hidden className={cn(pair, "text-xs text-muted-foreground")}>
          <span>On {placeName()}</span>
          <span />
          <span>In the container</span>
        </div>
      )}
      {d.ports.map((p) => {
        const by = /^\s*\d+\s*$/.test(p.host) && takenBy(p.host, isUdp(p), here)
        const free = by && freePort(Number(p.host), isUdp(p), here, d.ports.map((o) => o.host.trim()))
        return (
          <div key={p.id} className="flex flex-col gap-1.5">
            <div className={pair}>
              <Cell f={f} k={`${p.id}-host`} inputMode="numeric" aria-label={`Port on ${placeName()}`} value={p.host} onChange={(e) => change(p.id, { host: e.target.value })} />
              {arrow}
              <Cell f={f} k={`${p.id}-inside`} aria-label="Port in the container" value={p.inside} onChange={(e) => change(p.id, { inside: e.target.value })} />
              <Remove label={`Remove port ${p.host || p.inside}`} onClick={() => remove(p.id)} />
            </div>
            <Errors f={f} keys={[`${p.id}-host`, `${p.id}-inside`]} />
            {by && (
              <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                <span className="text-warn-text">{by} uses port {Number(p.host)} on {placeName()} now.</span>
                <Button type="button" variant="outline" size="sm" onClick={() => { change(p.id, { host: free || p.host }); f.focus(`${p.id}-host`) }}>
                  Use {free}
                </Button>
              </div>
            )}
          </div>
        )
      })}
      <div className="-ml-2">
        <Add f={f} k="add-port" onClick={add}>Add a port</Add>
      </div>
      {d.ports.length > 0 && (
        <Field orientation="horizontal">
          <Checkbox id={`${f.id}-shared`} checked={d.shared} onCheckedChange={(v) => set({ shared: v === true })} aria-describedby={`${f.id}-shared-help`} />
          <FieldContent>
            <FieldLabel htmlFor={`${f.id}-shared`} className="font-normal">Other computers can reach it too</FieldLabel>
            <FieldDescription id={`${f.id}-shared-help`}>{d.shared ? (pageAt() ? `Everyone who reaches ${pageAt()} can connect. Docker opens it past a firewall such as ufw, so give it a password.` : "Everyone in the same network can connect, also in a café. Give it a password.") : `Now only ${placeName()} can connect.`}</FieldDescription>
          </FieldContent>
        </Field>
      )}
    </FieldSet>
  )
}

// ---- environment

export function Values({ f }: { f: RunForm }) {
  const { d, set } = f
  const [pasting, setPasting] = React.useState(false)
  const [text, setText] = React.useState("")
  const [said, setSaid] = React.useState("")
  const change = (id: string, c: Partial<EnvRow>) => set({ env: d.env.map((e) => (e.id === id ? { ...e, ...c } : e)) })
  const add = () => {
    const row = { id: rowId(), name: "", value: "" }
    set({ env: [...d.env, row] })
    f.focus(`${row.id}-name`)
  }
  // take fills in a .env text: a name that is there gets the new value.
  const take = (from: string) => {
    const { env, bad } = readEnvText(from)
    const known = new Map(env.map((e) => [e.name, e.value]))
    const kept = d.env.filter((e) => e.name.trim() || e.value).map((e) => (known.has(e.name.trim()) ? { ...e, value: known.get(e.name.trim())!, missing: false } : e))
    const names = kept.map((e) => e.name.trim())
    set({ env: [...kept, ...env.filter((e) => !names.includes(e.name)).map((e) => ({ id: rowId(), ...e }))] })
    // Not which lines: they may hold a password.
    setSaid(`${plural(env.length, "value")} filled in.${bad.length ? ` ${plural(bad.length, "line")} left out, not written as NAME=value.` : ""}`)
    setText("")
    setPasting(false)
    f.focus("add-value")
  }
  const missing = d.env.filter((e) => e.missing && !e.value).map((e) => e.name)
  return (
    <FieldSet className="min-w-0 gap-2">
      <FieldLegend variant="label">Environment</FieldLegend>
      {d.env.map((e) => (
        <div key={e.id} className="flex flex-col gap-1.5">
          <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_1.75rem] items-center gap-x-2">
            <Cell
              f={f}
              k={`${e.id}-name`}
              className="font-mono"
              aria-label="Name"
              placeholder="NAME"
              value={e.name}
              onChange={(x) => change(e.id, { name: x.target.value })}
              onPaste={(x) => {
                const pasted = x.clipboardData.getData("text")
                if (!/^\s*(#.*\n\s*)*(export\s+)?[A-Za-z_][\w.-]*=/.test(pasted)) return
                x.preventDefault()
                take(pasted)
              }}
            />
            <Cell
              f={f}
              k={`${e.id}-value`}
              className="font-mono"
              type={isSecret(e.name, e.value) ? "password" : "text"}
              autoComplete={isSecret(e.name, e.value) ? "new-password" : "off"}
              aria-label={`Value of ${e.name || "this name"}`}
              placeholder={e.missing ? "Fill it in" : "Value"}
              value={e.value}
              onChange={(x) => change(e.id, { value: x.target.value })}
            />
            <Remove label={`Remove ${e.name || "this value"}`} onClick={() => { set({ env: d.env.filter((o) => o.id !== e.id) }); f.focus("add-value") }} />
          </div>
          <Errors f={f} keys={[`${e.id}-name`]} />
        </div>
      ))}
      {missing.length > 0 && <p role="status" className="text-warn-text">{nameList(missing)} came without {missing.length === 1 ? "its value" : "their values"}. Fill {missing.length === 1 ? "it" : "them"} in.</p>}
      {pasting ? (
        <div className="flex flex-col gap-2">
          <textarea
            id={`${f.id}-env-text`}
            aria-label="Text of a .env file"
            placeholder={"NAME=value\nOTHER=value"}
            rows={4}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onPaste={(e) => {
              if (text) return
              e.preventDefault()
              take(e.clipboardData.getData("text"))
            }}
            className="w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-1.5 font-mono text-base outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 md:text-sm dark:bg-input/30"
          />
          <div className="flex gap-2">
            <Button type="button" variant="outline" size="sm" disabled={!text.trim()} onClick={() => take(text)}>
              Fill in
            </Button>
            <Button type="button" variant="ghost" size="sm" onClick={() => { setText(""); setPasting(false); f.focus("add-value") }}>
              Cancel
            </Button>
          </div>
        </div>
      ) : (
        <div className="-ml-2 flex flex-wrap gap-1">
          <Add f={f} k="add-value" onClick={add}>Add a value</Add>
          <Button type="button" variant="ghost" size="sm" className="text-muted-foreground" onClick={() => { setSaid(""); setPasting(true); f.focus("env-text") }}>
            Paste a .env text
          </Button>
        </div>
      )}
      <p role="status" className="text-muted-foreground empty:hidden">{said}</p>
    </FieldSet>
  )
}

// ---- storage

export function Storage({ f }: { f: RunForm }) {
  const { d, here, set } = f
  const change = (id: string, c: Partial<MountRow>) => set({ mounts: d.mounts.map((m) => (m.id === id ? { ...m, ...c } : m)) })
  const add = () => {
    const row = { id: rowId(), volume: true, from: "", to: "", readOnly: false }
    set({ mounts: [...d.mounts, row] })
    f.focus(`${row.id}-from`)
  }
  return (
    <FieldSet className="min-w-0 gap-2">
      <FieldLegend variant="label">Storage</FieldLegend>
      <FieldDescription>What it writes anywhere else is lost once it is removed.</FieldDescription>
      <datalist id={`${f.id}-volumes`}>
        {volumesOf(here).map((v) => (
          <option key={v} value={v} />
        ))}
      </datalist>
      {d.mounts.map((m) => {
        const users = m.volume && m.from.trim() && !m.readOnly ? volumeUsers(m.from.trim(), here) : []
        return (
          <div key={m.id} className="flex flex-col gap-2 not-last:mb-2">
            <div className="flex items-center gap-4">
              <Select value={m.volume ? "volume" : "folder"} onValueChange={(v) => change(m.id, { volume: v === "volume" })}>
                <SelectTrigger aria-label="Where it is stored">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="volume">Volume</SelectItem>
                    <SelectItem value="folder">Folder of {placeName()}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
              <span className="flex items-center gap-2">
                <Checkbox id={`${f.id}-${m.id}-ro`} checked={m.readOnly} onCheckedChange={(v) => change(m.id, { readOnly: v === true })} />
                <FieldLabel htmlFor={`${f.id}-${m.id}-ro`} className="font-normal">Read only</FieldLabel>
              </span>
              <span className="ml-auto">
                <Remove label={`Remove ${m.from || "this storage"}`} onClick={() => { set({ mounts: d.mounts.filter((o) => o.id !== m.id) }); f.focus("add-storage") }} />
              </span>
            </div>
            <div className="grid grid-cols-[minmax(0,1fr)_1rem_minmax(0,1fr)] items-center gap-x-2">
              <Cell f={f} k={`${m.id}-from`} aria-label={m.volume ? "Name of the volume" : `Folder of ${placeName()}`} placeholder={m.volume ? "Name of it" : "~/Devs/my-app"} list={m.volume ? `${f.id}-volumes` : undefined} value={m.from} onChange={(e) => change(m.id, { from: e.target.value })} />
              {arrow}
              <Cell f={f} k={`${m.id}-to`} aria-label="Path in the container" placeholder="/data" value={m.to} onChange={(e) => change(m.id, { to: e.target.value })} />
            </div>
            <Errors f={f} keys={[`${m.id}-from`, `${m.id}-to`]} />
            {users.length > 0 && <p role="status" className="text-warn-text">{nameList(users)} {users.length === 1 ? "uses" : "use"} this volume too. Two databases on one volume break it.</p>}
          </div>
        )
      })}
      <div className="-ml-2">
        <Add f={f} k="add-storage" onClick={add}>Add storage</Add>
      </div>
    </FieldSet>
  )
}
