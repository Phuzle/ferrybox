// The host page's "Docker": how it is there, or how to look after it from
// here.

import { ArrowRightIcon } from "lucide-react"

import { Section } from "@/components/page"
import { State } from "@/components/state"
import { Button } from "@/components/ui/button"
import { overviewPath } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { addPath, countText, placeState } from "@/lib/docker-places"
import { Link } from "@/lib/router"
import { usePlaces } from "@/lib/use-places"

export function HostDocker({ name }: { name: string }) {
  const { places } = usePlaces()
  if (!places) return null
  const p = places.find((x) => x.at === name)
  const s = p && placeState(p)
  return (
    <Section title="Docker" plain>
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-t pt-3">
        {p && s ? (
          <div className="flex min-w-0 flex-wrap items-center gap-x-3">
            <State tone={s.tone}>{s.word}</State>
            <span className="text-muted-foreground">{countText(p)}</span>
          </div>
        ) : (
          <p className="min-w-0 flex-1 basis-64 text-muted-foreground">See and run its containers here, over ssh. Nothing is installed on it.</p>
        )}
        <Button asChild variant="outline">
          <Link href={p ? atPlace(name, overviewPath) : addPath(name)}>
            {p ? "Docker on this host" : "Manage Docker here"}
            <ArrowRightIcon data-icon="inline-end" />
          </Link>
        </Button>
      </div>
    </Section>
  )
}
