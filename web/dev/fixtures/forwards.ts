// forwards: the SSH Forwards screen (T-80) with one forward of each kind in
// each state the daemon reports: -L, -R and -D through the default hosts,
// connected, starting, retrying, port in use, waiting for you (ssh asked a
// question) and off; and kubectl port-forwards (T-54: via "kubectl", also on
// their cluster's page), connected, needing a program and refused. The SSM tunnel of the default fixture stays
// (it is on the Databases screen, not here). A drop of the -D forward is
// in the bell, linking its page.

import base, { paymentsCtx, tunnelStories, withTunnelLogs } from "./default"
import { TunnelStory } from "./tunnel-log"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

type F = Fixture["forwards"][number]

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const ssh = (id: number, host: string, kind: string, bindPort: number, extra: Partial<F>): F => ({
    id,
    host,
    kind,
    bindPort,
    enabled: true,
    created: iso(now - 2 * day),
    state: "connected",
    retries: 0,
    ...extra,
  })
  const refused = "exit status 255: ssh: connect to host 203.0.113.10 port 22: Operation timed out"
  f.forwards.push(
    ssh(3, "db-prod", "L", 15433, { bindAddr: "127.0.0.1", targetHost: "localhost", targetPort: 5432, since: iso(now - 2 * hour) }),
    ssh(4, "web-prod", "D", 1080, {
      state: "retrying",
      retries: 3,
      lastError: refused,
      lastErrorAt: iso(now - 30_000),
      nextTry: iso(now + 40_000),
    }),
    ssh(5, "web-prod", "R", 9000, { targetHost: "localhost", targetPort: 3000, since: iso(now - 50 * min) }),
    ssh(6, "pi", "L", 8443, {
      bindAddr: "127.0.0.1",
      targetHost: "localhost",
      targetPort: 443,
      state: "port-in-use",
      retries: 2,
      lastError: "127.0.0.1:8443 is in use by another program (node, pid 4711)",
      lastErrorAt: iso(now - 2 * min),
      nextTry: iso(now + 50_000),
    }),
    ssh(7, "staging", "D", 1081, { bindAddr: "0.0.0.0", public: true, state: "waiting-for-you", lastError: "ssh asked: deploy@staging.example.com's password:", lastErrorAt: iso(now - 90_000) }),
    ssh(8, "github.com", "L", 2222, { bindAddr: "127.0.0.1", targetHost: "ssh.github.com", targetPort: 443, state: "starting" }),
    ssh(9, "db-prod", "L", 16379, { targetHost: "redis.internal", targetPort: 6379, enabled: false, state: "off" }),
    ssh(10, paymentsCtx, "L", 8081, {
      bindAddr: "127.0.0.1",
      via: "kubectl",
      namespace: "default",
      resource: "svc/api",
      targetPort: 80,
      awsProfile: "prod-readonly",
      kubeCluster: "payments-eks",
      since: iso(now - 3 * hour),
    }),
    ssh(11, paymentsCtx, "L", 9090, {
      bindAddr: "127.0.0.1",
      via: "kubectl",
      namespace: "monitoring",
      resource: "svc/prometheus",
      targetPort: 9090,
      awsProfile: "prod-readonly",
      kubeCluster: "payments-eks",
      state: "needs-tool",
      retries: 1,
      needsTool: "kubectl",
      install: "brew install kubectl",
      lastError: "kubectl is not installed. Install it with: brew install kubectl, then press Try again",
      lastErrorAt: iso(now - 10 * min),
    }),
    // A context that is not an EKS cluster's: no cluster page to link.
    ssh(12, "minikube", "L", 5601, {
      bindAddr: "127.0.0.1",
      via: "kubectl",
      namespace: "logging",
      resource: "svc/kibana",
      targetPort: 5601,
      state: "not-allowed",
      retries: 1,
      lastError: 'pods "kibana-0" is forbidden: User "dev" cannot create resource "pods/portforward" in the namespace "logging"',
      lastErrorAt: iso(now - 20 * min),
    })
  )
  const stories = tunnelStories(now, f)
  const byId = (id: number) => f.forwards.find((x) => x.id === id)!
  stories[3] = new TunnelStory(byId(3)).starting(now - 2 * hour - 3_000).connected(now - 2 * hour)
  const socks = new TunnelStory(byId(4)).starting(now - day).connected(now - day + 2_000)
  socks.dropped(now - 5 * min, ["Timeout, server 203.0.113.10 not responding."], "exit status 255: Timeout, server 203.0.113.10 not responding", 1)
  for (let i = 0; i < 3; i++) socks.failed(now - 4 * min + i * 70_000, [`ssh: connect to host 203.0.113.10 port 22: Operation timed out`], refused, 40, i + 2)
  stories[4] = socks
  stories[5] = new TunnelStory(byId(5)).starting(now - 50 * min - 2_000).connected(now - 50 * min)
  stories[6] = new TunnelStory(byId(6))
    .starting(now - 4 * min)
    .failed(now - 2 * min, [], "127.0.0.1:8443 is in use by another program (node, pid 4711)", 50, 2)
  stories[7] = new TunnelStory(byId(7)).starting(now - 90_000)
  stories[8] = new TunnelStory(byId(8)).starting(now - 3_000)
  stories[9] = new TunnelStory(byId(9))
    .starting(now - 5 * day)
    .connected(now - 5 * day + 2_000)
    .stopped(now - 4 * day, "switched off from the dashboard")
  f.notifications.unshift({
    id: 10,
    kind: "forward.dropped",
    severity: "warning",
    title: "ferrybox: forward to web-prod dropped",
    body: `-D 1080: ${refused}. ferrybox keeps trying.`,
    link: "/ssh/forwards/4",
    key: "forward:4",
    count: 1,
    createdAt: iso(now - 5 * min),
    updatedAt: iso(now - 5 * min),
    read: false,
    dismissed: false,
    alerted: true,
  })
  return withTunnelLogs(f, stories)
}

export default fixture
