// The plan before a deployment of an app that exists (/apps/:app/plan):
// the newest at its source with today's variables. Nothing changes until
// Deploy; the token the plan gave is bound to exactly this.

import * as React from "react"
import { PlayIcon } from "lucide-react"

import { Failed, PageHeader, Reading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { runAction } from "@/lib/actions"
import { Link, navigate, useSearchParam } from "@/lib/router"
import { appPath, appsApi, deploymentPath, needsLogin, type Plan } from "@/pages/apps/api"
import { Beta, link } from "@/pages/apps/bits"
import { NeedsLogin } from "@/pages/apps/image-logins"
import { PlanView } from "@/pages/apps/plan-view"

export function PlanPage({ app }: { app: string }) {
  const env = useSearchParam("env") ?? "production"
  const [plan, setPlan] = React.useState<Plan>()
  const [error, setError] = React.useState<unknown>()
  const [busy, setBusy] = React.useState(false)
  const fetchPlan = React.useCallback(() => appsApi.plan(app, env).then(setPlan, setError), [app, env])
  React.useEffect(() => void fetchPlan(), [fetchPlan])
  const load = () => {
    setError(undefined)
    setPlan(undefined)
    void fetchPlan()
  }

  const deploy = async () => {
    if (!plan?.confirm) return
    setBusy(true)
    const r = await runAction(() => appsApi.deploy(app, env, plan.confirm!), { success: (d) => `Deploying version ${d.to} of ${app}`, error: "Could not start the deployment", invalidate: ["/v1/apps"] })
    setBusy(false)
    if (r.ok) navigate(deploymentPath(r.value.id))
    else load() // the token is used or stale: a fresh plan
  }

  return (
    <>
      <PageHeader
        title={plan ? `Deploy version ${plan.to?.number ?? plan.from + 1}` : `Deploy ${app}`}
        badges={<Beta />}
        summary={
          <>
            <Link href={appPath(app, undefined, env)} className={link}>
              {app}
            </Link>
            {env !== "production" && ` ${env}`}. Nothing has changed yet: this is what ferrybox will do, in this order.
          </>
        }
      />
      {needsLogin(error) ? (
        <NeedsLogin error={error} onSaved={load} />
      ) : error ? (
        <Failed title="Could not make the plan" error={error} onRetry={load} />
      ) : !plan ? (
        <Reading what="the plan" />
      ) : (
        <>
          <PlanView p={plan} />
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" asChild>
              <Link href={appPath(app, undefined, env)}>Cancel</Link>
            </Button>
            <Button disabled={busy || !!plan.refused || !plan.confirm} onClick={() => void deploy()}>
              {busy ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
              Deploy
            </Button>
          </div>
        </>
      )}
    </>
  )
}
