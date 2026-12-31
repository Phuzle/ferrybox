// "Add the record for me": where a domain's check says that its record is
// missing or wrong. The daemon proposes the smallest change; the same
// question with old and new comes before it.

import * as React from "react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { Link } from "@/lib/router"
import { appsApi, type Domain } from "@/pages/apps/api"
import { changeBody, dnsApi, zonePath, type DNSHelp } from "@/pages/domains/api"
import { Review, type Job } from "@/pages/domains/review"

export const wantsRecord = (d: Pick<Domain, "dns">) => d.dns.state === "missing" || d.dns.state === "wrong"

const titles: Partial<Record<DNSHelp["state"], (d: string) => string>> = {
  add: (d) => `Add the record of ${d}`,
  change: (d) => `Change the record of ${d}`,
  remove: (d) => `Remove a record of ${d}`,
}

export function AddRecord({ app, env, domain }: { app: string; env: string; domain: string }) {
  const [open, setOpen] = React.useState(false)
  return (
    <>
      <Button variant="outline" size="sm" className="w-fit" onClick={() => setOpen(true)}>
        {/* The word alone, but for a screen reader: whose. */}
        Add the record for me<span className="sr-only">: {domain}</span>
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-lg">{open && <Steps app={app} env={env} domain={domain} onClose={() => setOpen(false)} />}</DialogContent>
      </Dialog>
    </>
  )
}

function Steps({ app, env, domain, onClose }: { app: string; env: string; domain: string; onClose: () => void }) {
  const [help, setHelp] = React.useState<DNSHelp>()
  const [job, setJob] = React.useState<Job>()
  const [problem, setProblem] = React.useState<string>()
  React.useEffect(() => {
    let gone = false
    dnsApi.help(domain).then(
      (h) => {
        if (gone) return
        setHelp(h)
        const title = titles[h.state]?.(domain)
        if (!title || !h.zone) return
        const zone = h.zone.id
        const body = changeBody(h.was, h.want)
        setJob({
          title,
          why: h.why,
          send: (token) => dnsApi.change(zone, body, token),
          // The domain's own check, so its page says how it is now.
          after: () => void runAction(() => appsApi.checkDomain(app, env, domain), { error: `Could not check ${domain}`, invalidate: ["/v1/apps"] }),
        })
      },
      (e) => !gone && setProblem(errorMessage(e))
    )
    return () => {
      gone = true
    }
  }, [app, env, domain])
  if (job) return <Review job={job} onClose={onClose} />
  return (
    <>
      <DialogHeader>
        <DialogTitle className="wrap-anywhere">{domain}</DialogTitle>
        <DialogDescription>
          {help ? (
            help.why
          ) : (
            (problem ?? (
              <span role="status" className="flex items-center gap-2">
                <Spinner /> Looking at your DNS providers
              </span>
            ))
          )}
        </DialogDescription>
      </DialogHeader>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Close
        </Button>
        {(help || problem) && (
          <Button asChild>
            <Link href={help?.zone ? zonePath(help.zone.id) : "/apps/domains"}>{help?.zone ? `Open ${help.zone.name}` : "Open Domains"}</Link>
          </Button>
        )}
      </DialogFooter>
    </>
  )
}
