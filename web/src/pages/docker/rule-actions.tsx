// What one can do with a rule, the same on the list and on its page.

import { runAction } from "@/lib/actions"
import { queryCache } from "@/lib/query"
import { dockerChanged } from "@/lib/docker"
import { ruleKeys, rulePath, rulesApi, rulesChanged, sameSettings, type Rule, type RuleDetail, type RuleKind, type RuleList, type RuleSettings } from "@/lib/docker-rules"
import { navigate } from "@/lib/router"
import { undoIf } from "@/lib/undo"

// put shows a rule as an answer has it, before the list is read again.
function put(r: RuleDetail) {
  queryCache.set<RuleDetail>(ruleKeys.rule(r.id), () => r)
  if (queryCache.state<RuleList>(ruleKeys.list).data) queryCache.set<RuleList>(ruleKeys.list, (l) => ({ ...l!, rules: l!.rules.map((x) => (x.id === r.id ? r : x)) }))
}

export function flipRule(r: Rule, on: boolean) {
  return runAction(async () => put(await rulesApi.change(r.id, { on })), {
    success: {
      title: r.kind === "repair" ? `Automatic repair is ${on ? "on" : "off"}` : `Rule turned ${on ? "on" : "off"}`,
      description: r.kind === "repair" ? (on ? "It never restarts a container." : undefined) : r.text,
      undo: {
        undo: () =>
          void undoIf({
            unchanged: async () => (await rulesApi.read(r.id)).on === on,
            undo: () => rulesApi.change(r.id, { on: !on }),
            success: `Rule turned ${on ? "off" : "on"} again`,
            error: "Could not undo it",
            invalidate: rulesChanged,
          }),
      },
    },
    error: `Could not turn the rule ${on ? "on" : "off"}`,
    invalidate: rulesChanged,
  })
}

export async function addRule(kind: RuleKind, settings: RuleSettings): Promise<boolean> {
  const did = await runAction(() => rulesApi.add(kind, settings), {
    success: (r) => ({ title: "Rule added", description: r.text, undo: { label: "Open", undo: () => navigate(rulePath(r.id)) } }),
    error: "Could not add the rule",
    invalidate: rulesChanged,
  })
  return did.ok
}

export async function saveRule(r: Rule, settings: RuleSettings): Promise<boolean> {
  const did = await runAction(
    async () => {
      const now = await rulesApi.change(r.id, { settings })
      put(now)
      return now
    },
    {
      success: (now) => ({
        title: "Rule saved",
        description: now.text,
        undo: {
          undo: () =>
            void undoIf({
              unchanged: async () => sameSettings((await rulesApi.read(r.id)).settings, now.settings),
              undo: () => rulesApi.change(r.id, { settings: r.settings }),
              success: "The rule is as it was",
              error: "Could not undo it",
              invalidate: rulesChanged,
            }),
        },
      }),
      error: "Could not save the rule",
      invalidate: rulesChanged,
    }
  )
  return did.ok
}

export async function removeRule(r: Rule): Promise<boolean> {
  const did = await runAction(() => rulesApi.remove(r.id), {
    success: {
      title: "Rule deleted",
      description: r.text,
      undo: { label: "Add it again", undo: () => void runAction(() => rulesApi.add(r.kind, r.settings, r.on), { success: "The rule is back", error: "Could not add it again", invalidate: rulesChanged }) },
    },
    error: "Could not delete the rule",
    invalidate: rulesChanged,
  })
  return did.ok
}

export function protect(name: string, on: boolean) {
  const send = (v: boolean) => rulesApi.protect(name, v)
  const text = (v: boolean) => (v ? `${name} is protected` : `${name} is not protected any more`)
  return runAction(() => send(on), {
    success: { title: text(on), description: on ? "No rule touches it." : "Rules may stop, restart or limit it.", undo: { undo: () => void runAction(() => send(!on), { success: text(!on), error: "Could not undo it", invalidate: dockerChanged }) } },
    error: "Could not change its protection",
    invalidate: dockerChanged,
  })
}
