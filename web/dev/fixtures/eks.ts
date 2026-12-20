// eks: the default setup with a kubectl port-forward to orders-eks in
// every state (T-54), to look at the cluster page's forwards table, their
// actions, history and logs: connected and off (as in default), starting,
// retrying after the pod went away, port-in-use, needs-tool (kubectl was
// missing when it started) and, on sandbox-eks whose AWS sign-in is gone,
// needs-aws-sign-in.

import base, { ordersCtx, sandboxCtx, tunnelStories, withTunnelLogs } from "./default"
import { awsLines, TunnelStory } from "./tunnel-log"
import { hour, iso, min, type Fixture, type FixtureFn } from "./types"

type F = Fixture["forwards"][number]

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const kube = (id: number, port: number, target: number, resource: string, extra: Partial<F>): F => ({
    id,
    host: ordersCtx,
    kind: "L",
    bindAddr: "127.0.0.1",
    bindPort: port,
    targetPort: target,
    via: "kubectl",
    namespace: "shop",
    resource,
    awsProfile: "dev",
    kubeCluster: "orders-eks",
    enabled: true,
    created: iso(now - hour),
    state: "connected",
    retries: 0,
    ...extra,
  })
  const lostPod = "exit status 1: error: error upgrading connection: container not found (\"api\")"
  const portTaken = "listen tcp4 127.0.0.1:15432: bind: address already in use"
  const noKubectl = "kubectl is not installed. Install it with: brew install kubectl, then press Try again"
  const signIn = "needs AWS sign-in: exit status 1: Error when retrieving token from sso: Token has expired and refresh failed"
  f.forwards.push(
    kube(22, 13000, 3000, "svc/grafana", { namespace: "monitoring", state: "starting", created: iso(now - 5_000) }),
    kube(23, 18081, 8080, "svc/api", {
      state: "retrying",
      retries: 4,
      lastError: lostPod,
      lastErrorAt: iso(now - 40_000),
      nextTry: iso(now + 20_000),
    }),
    // 15432 is the dev tunnel's: this one cannot listen on it.
    kube(24, 15432, 5432, "svc/orders-pg", {
      enabled: true,
      state: "port-in-use",
      retries: 2,
      lastError: portTaken,
      lastErrorAt: iso(now - 2 * min),
      nextTry: iso(now + min),
    }),
    kube(25, 16379, 6379, "svc/redis", {
      state: "needs-tool",
      retries: 1,
      lastError: noKubectl,
      lastErrorAt: iso(now - 10 * min),
      needsTool: "kubectl",
      install: "brew install kubectl",
    }),
    kube(26, 18443, 443, "svc/ingress-nginx-controller", {
      host: sandboxCtx,
      namespace: "ingress-nginx",
      awsProfile: "sandbox-admin",
      kubeCluster: "sandbox-eks",
      state: "needs-aws-sign-in",
      retries: 3,
      lastError: signIn,
      lastErrorAt: iso(now - 5 * min),
    })
  )
  const stories = tunnelStories(now, f)
  const by = (id: number) => f.forwards.find((x) => x.id === id)!
  stories[22] = new TunnelStory(by(22)).starting(now - 5_000)
  const api = new TunnelStory(by(23)).starting(now - hour).connected(now - hour + 1_400).client(now - 30 * min)
  api.dropped(now - 4 * min, awsLines.podGone("api-5f7d8c9b4-q8w2e"), lostPod, 10)
  for (let i = 0; i < 3; i++) api.failed(now - 3 * min + i * 50_000, [], lostPod, 20, i + 2)
  stories[23] = api
  stories[24] = new TunnelStory(by(24))
    .starting(now - 3 * min)
    .failed(now - 3 * min + 500, [`Unable to listen on port 15432: Listeners failed to create with the following errors: [${portTaken}]`], portTaken, 60, 1)
    .failed(now - 2 * min, [`Unable to listen on port 15432: Listeners failed to create with the following errors: [${portTaken}]`], portTaken, 60, 2)
  stories[25] = new TunnelStory(by(25)).starting(now - 10 * min).needsTool(now - 10 * min, noKubectl)
  stories[26] = new TunnelStory(by(26))
    .starting(now - 2 * hour)
    .connected(now - 2 * hour + 1_000)
    .dropped(now - 5 * min, awsLines.expired, signIn, 60)
  return withTunnelLogs(f, stories)
}

export default fixture
