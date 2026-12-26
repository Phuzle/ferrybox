// The rules about one container, on its page.

import { Field, Section } from "@/components/page"
import { Switch } from "@/components/ui/switch"
import type { Container } from "@/lib/docker-api"
import { isAbout, ruleKeys, rulePath, rulesPath, touches, type RuleList } from "@/lib/docker-rules"
import { atPlace } from "@/lib/docker-place"
import { Link } from "@/lib/router"
import { usePlace } from "@/lib/use-place"
import { useQuery } from "@/lib/use-query"
import { quietLink } from "@/pages/docker/bits"
import { protect } from "@/pages/docker/rule-actions"

export function RulesAbout({ c }: { c: Container }) {
  const { at } = usePlace()
  const rules = useQuery<RuleList>(ruleKeys(at).list, { pollMs: 30_000 }).data?.rules.filter((r) => isAbout(r.kind, r.settings, c)) ?? []
  return (
    <Section title="Automation">
      <Field label="Protected">
        <div className="flex items-start gap-3">
          <Switch checked={!!c.protected} aria-label={`Protect ${c.name} from rules`} onCheckedChange={(on) => void protect(at, c.name, on)} />
          <span className="min-w-0">{c.protected ? "No rule stops, restarts or limits it" : "Rules may stop, restart or limit it"}</span>
        </div>
      </Field>
      <Field label="Rules about it">
        {rules.length ? (
          <ul className="flex flex-col gap-1.5">
            {rules.map((r) => (
              <li key={r.id}>
                <Link href={rulePath(r.id, at)} className={quietLink}>
                  {r.text}
                </Link>
                <span className="text-muted-foreground">{!r.on ? ", off" : c.protected && touches(r.kind, r.settings) ? ", leaves it alone" : ""}</span>
              </li>
            ))}
          </ul>
        ) : (
          <>
            None.{" "}
            <Link href={atPlace(at, rulesPath)} className={quietLink}>
              See all rules
            </Link>
          </>
        )}
      </Field>
    </Section>
  )
}
