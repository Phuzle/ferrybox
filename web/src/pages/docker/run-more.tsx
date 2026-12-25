// What is behind "More options": values, storage, limits, and how it runs.

import { Checkbox } from "@/components/ui/checkbox"
import { Field, FieldContent, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { nameList, size } from "@/lib/docker"
import type { RestartRule } from "@/lib/docker-api"
import { limitsFor, networksOf, onNetwork } from "@/lib/docker-run-draft"
import { plural } from "@/lib/format"
import { Storage, Values, type RunForm } from "@/pages/docker/run-fields"

const endings: [RestartRule, string][] = [
  ["no", "It does not start again"],
  ["unless-stopped", "It starts again, unless you stopped it"],
  ["always", "It always starts again"],
]
// The select's own word for Docker's network: it can't hold an empty one.
const own = "own"

export function More({ f, look }: { f: RunForm; look: string }) {
  const { d, here, set, id } = f
  const networks = networksOf(here)
  const others = d.network ? onNetwork(d.network, here) : []
  const limits = limitsFor(look, here)
  const bad = f.problem
  // Only a pasted command or another container brings the fourth one.
  const ends: [RestartRule, string][] = d.restart === "on-failure" ? [...endings, ["on-failure", `It starts again after a failure${d.tries ? `, up to ${plural(d.tries, "time")}` : ""}`]] : endings
  const some = networks.length > 0 ? onNetwork(networks[networks.length - 1], here)[0] : undefined
  return (
    <FieldGroup>
      <Values f={f} />
      <Storage f={f} />
      <div className="flex flex-col gap-2">
        <div className="grid grid-cols-2 gap-4">
          <Field data-invalid={!!bad("memory")}>
            <FieldLabel htmlFor={`${id}-memory`}>Memory, in GB</FieldLabel>
            <Input id={`${id}-memory`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={d.memory} onChange={(e) => set({ memory: e.target.value })} onBlur={() => f.leave("memory")} aria-invalid={!!bad("memory") || undefined} aria-describedby={`${id}-limits`} />
            {bad("memory") && <FieldError>{bad("memory")}</FieldError>}
          </Field>
          <Field data-invalid={!!bad("cpus")}>
            <FieldLabel htmlFor={`${id}-cpus`}>CPU, in cores</FieldLabel>
            <Input id={`${id}-cpus`} type="number" inputMode="decimal" step="any" min="0" placeholder="No limit" value={d.cpus} onChange={(e) => set({ cpus: e.target.value })} onBlur={() => f.leave("cpus")} aria-invalid={!!bad("cpus") || undefined} aria-describedby={`${id}-limits`} />
            {bad("cpus") && <FieldError>{bad("cpus")}</FieldError>}
          </Field>
        </div>
        <div id={`${id}-limits`}>
          {d.memory.trim() ? (
            <FieldDescription>The most it may use. {limits.why}</FieldDescription>
          ) : (
            <p role="status" className="text-warn-text">Without a limit it can use up all {here.machine ? size(here.machine.memory) : "the memory"}, and every other container stops working.</p>
          )}
        </div>
      </div>
      <Field>
        <FieldLabel htmlFor={`${id}-restart`}>If it ends</FieldLabel>
        <Select value={d.restart} onValueChange={(v) => set({ restart: v as RestartRule })}>
          <SelectTrigger id={`${id}-restart`} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {ends.map(([v, text]) => (
                <SelectItem key={v} value={v}>
                  {text}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      </Field>
      <Field orientation="horizontal">
        <Checkbox id={`${id}-test`} checked={d.temporary} onCheckedChange={(v) => set({ temporary: v === true })} aria-describedby={`${id}-test-help`} />
        <FieldContent>
          <FieldLabel htmlFor={`${id}-test`} className="font-normal">Test container</FieldLabel>
          <FieldDescription id={`${id}-test-help`}>It is listed with the other test containers, which you can stop all at once.</FieldDescription>
        </FieldContent>
      </Field>
      <Field data-invalid={!!bad("network")}>
        <FieldLabel htmlFor={`${id}-network`}>Network</FieldLabel>
        <Select value={d.network || own} onValueChange={(v) => set({ network: v === own ? "" : v })}>
          <SelectTrigger id={`${id}-network`} className="w-full" aria-invalid={!!bad("network") || undefined} aria-describedby={`${id}-network-help`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value={own}>None of a project</SelectItem>
              {[...new Set([...networks, ...(d.network ? [d.network] : [])])].map((n) => (
                <SelectItem key={n} value={n}>
                  {n === "none" ? "No network at all" : n}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        <div id={`${id}-network-help`}>
          {bad("network") ? (
            <FieldError>{bad("network")}</FieldError>
          ) : others.length > 0 ? (
            <FieldDescription>It reaches {others.length > 3 ? `${others.slice(0, 2).join(", ")} and ${others.length - 2} more` : nameList(others)} by name.</FieldDescription>
          ) : (
            some && <FieldDescription>Join a project to reach its containers by name, such as {some}.</FieldDescription>
          )}
        </div>
      </Field>
      <Field data-invalid={!!bad("command")}>
        <FieldLabel htmlFor={`${id}-command`}>Command</FieldLabel>
        <Input id={`${id}-command`} className="font-mono" placeholder="The image's own" autoComplete="off" autoCapitalize="none" spellCheck={false} value={d.command} onChange={(e) => set({ command: e.target.value })} onBlur={() => f.leave("command")} aria-invalid={!!bad("command") || undefined} />
        {bad("command") && <FieldError>{bad("command")}</FieldError>}
      </Field>
    </FieldGroup>
  )
}
