// Save as template (T-116 should 7, 9): the live version of an environment
// becomes a template. Before it saves, the dialog lists every value the
// template would keep; the private ones (a password in an address, a
// domain, the app's name) start as "ask for it". A taken name asks again.

import * as React from "react"
import { LayoutTemplateIcon } from "lucide-react"

import { Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field as FormField, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { errorMessage, runAction } from "@/lib/actions"
import { appsApi, appsKeys, errorCode, type App, type Environment, type Kept } from "@/pages/apps/api"
import { Ask } from "@/pages/apps/bits"
import { namePattern } from "@/pages/apps/words"

type Step = { name: string; title: string; kept?: Kept[]; ask: string[]; taken?: string; problem?: string }

export function SaveAsTemplate({ a, e }: { a: App; e: Environment }) {
  const [step, setStep] = React.useState<Step>()
  const [busy, setBusy] = React.useState(false)
  if (!e.current) return null

  const look = async () => {
    if (!step) return
    setBusy(true)
    try {
      const t = await appsApi.saveTemplate(a.name, e.name, { name: step.name, title: step.title, preview: true })
      const kept = t.kept ?? []
      setStep({ ...step, kept, ask: kept.filter((k) => k.ask && !k.cant_ask).map((k) => k.name), problem: undefined })
    } catch (err) {
      setStep({ ...step, problem: errorMessage(err) })
    } finally {
      setBusy(false)
    }
  }
  const save = async (replace = false) => {
    if (!step) return
    setBusy(true)
    const r = await runAction(() => appsApi.saveTemplate(a.name, e.name, { name: step.name, title: step.title, ask: step.ask, replace }), {
      success: (t) => ({ title: `Saved the template ${t.name}`, description: "New app offers it now." }),
      error: "Could not save the template",
      invalidate: [appsKeys.templates],
      quiet: true,
    })
    setBusy(false)
    if (r.ok) return setStep(undefined)
    if (errorCode(r.error) === "name_taken") return setStep({ ...step, taken: errorMessage(r.error) })
    setStep({ ...step, problem: errorMessage(r.error) })
  }
  const askFor = (name: string, yes: boolean) => step && setStep({ ...step, ask: yes ? [...step.ask, name] : step.ask.filter((x) => x !== name) })

  return (
    <Section title="Template" plain>
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="outline" onClick={() => setStep({ name: `${a.name}-template`, title: a.title, ask: [] })}>
          <LayoutTemplateIcon data-icon="inline-start" />
          Save as template
        </Button>
        <span className="text-sm text-muted-foreground">
          Version {e.current} of {e.name}, as a template for new apps. Secrets never go into it.
        </span>
      </div>
      <Ask
        open={!!step && !step.taken}
        title="Save as template"
        body={step?.kept ? "These values would go into the template. Tick the ones each new app should be asked for instead." : "Name the template; then see what it keeps."}
        action={step?.kept ? "Save" : "Next"}
        busy={busy}
        disabled={!step || !namePattern.test(step.name) || !step.title.trim()}
        onYes={() => void (step?.kept ? save() : look())}
        onClose={() => setStep(undefined)}
      >
        {step && (
          <FieldGroup>
            <FormField>
              <FieldLabel htmlFor="tname">Name</FieldLabel>
              <Input id="tname" value={step.name} onChange={(ev) => setStep({ ...step, name: ev.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""), kept: undefined })} autoComplete="off" />
            </FormField>
            <FormField>
              <FieldLabel htmlFor="ttitle">Title</FieldLabel>
              <Input id="ttitle" value={step.title} onChange={(ev) => setStep({ ...step, title: ev.target.value, kept: undefined })} autoComplete="off" />
            </FormField>
            {step.kept && step.kept.length === 0 && <FieldDescription>It keeps no values: every variable is asked for.</FieldDescription>}
            {step.kept?.map((k) =>
              // What can't be asked for (a command, a label, a value that reads other variables) says why.
              k.cant_ask ? (
                <div key={`${k.service ?? ""}/${k.name}`} className="flex min-w-0 flex-col text-sm">
                  <span>
                    Keeps <code className="font-mono">{k.name}</code>
                    {k.service && <span className="text-muted-foreground"> (written in {k.service})</span>}
                    {k.ask && <span className="text-warn-text"> It looks private.</span>}
                  </span>
                  <code className="font-mono text-xs text-muted-foreground wrap-anywhere">{k.value}</code>
                  <span className="text-xs text-muted-foreground">{k.cant_ask}</span>
                </div>
              ) : (
              <div key={`${k.service ?? ""}/${k.name}`} className="flex items-start gap-2">
                <Checkbox id={`ask-${k.service ?? ""}-${k.name}`} checked={step.ask.includes(k.name)} onCheckedChange={(c) => askFor(k.name, c === true)} />
                <label htmlFor={`ask-${k.service ?? ""}-${k.name}`} className="flex min-w-0 flex-col text-sm">
                  <span>
                    Ask for <code className="font-mono">{k.name}</code>
                    {k.service && <span className="text-muted-foreground"> (written in {k.service})</span>}
                  </span>
                  <code className="font-mono text-xs text-muted-foreground wrap-anywhere">{k.value}</code>
                </label>
              </div>
              )
            )}
            {step.problem && <FieldDescription className="text-destructive">{step.problem}</FieldDescription>}
          </FieldGroup>
        )}
      </Ask>
      <Ask open={!!step?.taken} title={`Replace ${step?.name ?? ""}?`} body={step?.taken ?? ""} action="Replace" destructive busy={busy} onYes={() => void save(true)} onClose={() => step && setStep({ ...step, taken: undefined })} />
    </Section>
  )
}
