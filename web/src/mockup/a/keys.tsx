import { CopyIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { copyText } from "@/lib/actions"
import { typeText } from "@/lib/keys"

import { Failed, Nothing, State, Waiting } from "../bits"
import { keyAge, keyPlace, KeyPrompts } from "../keys-bits"
import { ProposedLinks } from "../proposed/links"
import { Go, to } from "../route"
import { useWorld } from "../world"
import { aParts } from "./parts"

const { Page, Section, Row } = aParts

export function Keys() {
  const w = useWorld()
  const keys = w.keys.data?.keys ?? []
  return (
    <Page title="Keys" lead="What this Mac logs in with. A private key never leaves it.">
      <KeyPrompts w={w} />
      {w.keys.error && !w.keys.data ? (
        <Failed what="the keys" error={w.keys.error} />
      ) : w.keys.loading ? (
        <Waiting rows={3} what="keys" />
      ) : keys.length === 0 ? (
        <Nothing title="No keys yet">Add a server, and ferrybox can make a key for it in the same step.</Nothing>
      ) : (
        <Section title="Your keys">
          {keys.map((k) => (
            <Row
              key={k.id}
              title={k.name}
              detail={typeText(k.type, k.bits)}
              middle={
                <span className="text-sm">
                  {!k.hosts?.length ? <span className="text-muted-foreground">On no server</span> : k.hosts.map((h, i) => <span key={h}>{i > 0 && ", "}<Go to={to.server(h)} className="underline-offset-4 hover:underline">{h}</Go></span>)}
                </span>
              }
              state={
                <span className="flex flex-col">
                  <State tone={keyAge(k, w.now).tone}>{keyAge(k, w.now).words}</State>
                  <span className="text-sm text-muted-foreground">{keyPlace[k.location]}</span>
                </span>
              }
              actions={
                <Button variant="outline" onClick={() => void copyText(k.public_key, "the public key")}>
                  <CopyIcon data-icon="inline-start" />
                  Copy public key
                </Button>
              }
            />
          ))}
        </Section>
      )}
      <ProposedLinks area="keys" />
    </Page>
  )
}
