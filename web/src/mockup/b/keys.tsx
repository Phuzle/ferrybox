import { CopyIcon, KeyRoundIcon, ServerIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { copyText } from "@/lib/actions"
import { typeText } from "@/lib/keys"

import { Failed, Nothing, State, Waiting } from "../bits"
import { keyAge, keyPlace, KeyPrompts } from "../keys-bits"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { hostTone, servers, useWorld } from "../world"
import { bParts } from "./parts"
import { Line } from "./route-line"

const { Page } = bParts

// A key is what opens a place, so each is drawn with the doors it opens.
export function Keys() {
  const w = useWorld()
  const keys = w.keys.data?.keys ?? []
  const all = servers(w)
  return (
    <Page title="Keys" lead="What this Mac opens the servers with. A private key never leaves it.">
      <KeyPrompts w={w} />
      {w.keys.error && !w.keys.data ? (
        <Failed what="the keys" error={w.keys.error} />
      ) : w.keys.loading ? (
        <Waiting rows={3} what="keys" />
      ) : keys.length === 0 ? (
        <Nothing title="No keys yet">Add a server, and ferrybox can make a key for it in the same step.</Nothing>
      ) : (
        <ul className="flex flex-col gap-4">
          {keys.map((k) => (
            <li key={k.id} className="rounded-lg border border-border bg-card px-4 py-4 md:px-6">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                <span className="grid size-10 shrink-0 place-items-center rounded-full border-2 border-foreground">
                  <KeyRoundIcon className="size-5" aria-hidden />
                </span>
                <div className="min-w-0 flex-1 basis-40">
                  <h2 className="font-semibold break-words">{k.name}</h2>
                  <p className="text-sm text-muted-foreground">
                    {typeText(k.type, k.bits)}. {keyPlace[k.location]}
                  </p>
                </div>
                <State tone={keyAge(k, w.now).tone}>{keyAge(k, w.now).words}</State>
                <Button variant="outline" onClick={() => void copyText(k.public_key, "the public key")}>
                  <CopyIcon data-icon="inline-start" />
                  Copy public key
                </Button>
              </div>
              {!k.hosts?.length ? (
                <p className="mt-3 text-sm text-muted-foreground">It opens no server.</p>
              ) : (
                <ul className="ml-[19px]">
                  {k.hosts.map((h, i, list) => {
                    const host = all.find((x) => x.name === h)
                    return (
                      <li key={h} className="relative flex h-10 items-center gap-2.5 pl-12">
                        <span aria-hidden className={`absolute top-0 left-0 w-0.5 bg-foreground ${i === list.length - 1 ? "h-1/2" : "h-full"}`} />
                        <Line tone={host ? hostTone(host) : "idle"} className="absolute top-1/2 left-0.5 w-9 -translate-y-1/2" />
                        <ServerIcon className="size-4 text-muted-foreground" aria-hidden />
                        <Go to={to.server(h)} className="font-medium underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring">
                          {h}
                        </Go>
                      </li>
                    )
                  })}
                </ul>
              )}
            </li>
          ))}
        </ul>
      )}
      <ProposedLinks area="keys" />
    </Page>
  )
}
