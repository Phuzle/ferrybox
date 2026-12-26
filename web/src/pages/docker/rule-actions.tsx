// What one can do with a rule, the same on the list and on its page. at is
// the place it is of.

import { runAction } from "@/lib/actions"
import { queryCache } from "@/lib/query"
import { placeAt } from "@/lib/docker-api"
import { onPlace } from "@/lib/docker-place"
import { ruleKeys, rulePath, rulesApi, rulesChanged, sameSettings, type Rule, type RuleDetail, type RuleKind, type RuleList, type RuleSettings } from "@/lib/docker-rules"
import { navigate } from "@/lib/router"
import { undoIf } from "@/lib/undo"

// put shows a rule as an answer has it, before the list is read again.
function put(at: string, r: RuleDetail) {
  const keys = ruleKeys(at)
  queryCache.set<RuleDetail>(keys.rule(r.id), () => r)
  if (queryCache.state<RuleList>(keys.list).data) queryCache.set<RuleList>(keys.list, (l) => ({ ...l!, rules: l!.rules.map((x) => (x.id === r.id ? r : x)) }))
}

export function flipRule(at: string, r: Rule, on: boolean) {
  return runAction(async () => put(at, await rulesApi(at).change(r.id, { on })), {
    success: {
      title: r.kind === "repair" ? `Automatic repair is ${on ? "on" : "off"}` : `Rule turned ${on ? "on" : "off"}${onPlace(at)}`,
      description: r.kind === "repair" ? (on ? "It never restarts a container." : undefined) : r.text,
      undo: {
        undo: () =>
          void undoIf({
            unchanged: async () => (await rulesApi(at).read(r.id)).on === on,
            undo: () => rulesApi(at).change(r.id, { on: !on }),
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

export async function addRule(at: string, kind: RuleKind, settings: RuleSettings): Promise<boolean> {
  const did = await runAction(() => rulesApi(at).add(kind, settings), {
    success: (r) => ({ title: `Rule added${onPlace(at)}`, description: r.text, undo: { label: "Open", undo: () => navigate(rulePath(r.id, at)) } }),
    error: "Could not add the rule",
    invalidate: rulesChanged,
  })
  return did.ok
}

export async function saveRule(at: string, r: Rule, settings: RuleSettings): Promise<boolean> {
  const did = await runAction(
    async () => {
      const now = await rulesApi(at).change(r.id, { settings })
      put(at, now)
      return now
    },
    {
      success: (now) => ({
        title: `Rule saved${onPlace(at)}`,
        description: now.text,
        undo: {
          undo: () =>
            void undoIf({
              unchanged: async () => sameSettings((await rulesApi(at).read(r.id)).settings, now.settings),
              undo: () => rulesApi(at).change(r.id, { settings: r.settings }),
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

export async function removeRule(at: string, r: Rule): Promise<boolean> {
  const did = await runAction(() => rulesApi(at).remove(r.id), {
    success: {
      title: `Rule deleted${onPlace(at)}`,
      description: r.text,
      undo: { label: "Add it again", undo: () => void runAction(() => rulesApi(at).add(r.kind, r.settings, r.on), { success: "The rule is back", error: "Could not add it again", invalidate: rulesChanged }) },
    },
    error: "Could not delete the rule",
    invalidate: rulesChanged,
  })
  return did.ok
}

export function protect(at: string, name: string, on: boolean) {
  const send = (v: boolean) => rulesApi(at).protect(name, v)
  const text = (v: boolean) => (v ? `${name}${onPlace(at)} is protected` : `${name}${onPlace(at)} is not protected any more`)
  return runAction(() => send(on), {
    success: { title: text(on), description: on ? "No rule touches it." : "Rules may stop, restart or limit it.", undo: { undo: () => void runAction(() => send(!on), { success: text(!on), error: "Could not undo it", invalidate: placeAt(at).changed }) } },
    error: "Could not change its protection",
    invalidate: placeAt(at).changed,
  })
}
