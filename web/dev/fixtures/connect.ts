// connect: the database page's Connect section (T-79) and a closed
// tunnel's log (T-78), in profile dev:
//
//   - orders-db: Postgres, password only (IAM database authentication
//     off), its tunnel on localhost:15432 connected;
//   - events: Aurora MySQL with IAM database authentication on, its tunnel
//     on localhost:13306 closed 20 minutes ago (the log ends with
//     "Tunnel closed at …"; switch it on and it follows again);
//   - analytics: Aurora MySQL with no tunnel ("open a tunnel first").

import base, { tunnelStories, withTunnelLogs } from "./default"
import { TunnelStory } from "./tunnel-log"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const dev = f.aws.databases.dev
  Object.assign(dev.find((d) => d.id === "orders-db")!, { iam_auth: false })
  dev.push({
    id: "events",
    kind: "cluster",
    engine: "aurora-mysql",
    engine_version: "8.0.mysql_aurora.3.05.2",
    status: "available",
    host: "events.cluster-abc123.eu-west-1.rds.amazonaws.com",
    reader: "events.cluster-ro-abc123.eu-west-1.rds.amazonaws.com",
    port: 3306,
    db_name: "events",
    master_user: "admin",
    iam_auth: true,
    iam_token: true,
    vpc: "vpc-0mock1",
  })
  f.forwards.push({
    id: 3,
    host: "dev",
    kind: "L",
    bindAddr: "127.0.0.1",
    bindPort: 13306,
    targetHost: "events.cluster-abc123.eu-west-1.rds.amazonaws.com",
    targetPort: 3306,
    via: "ssm",
    instance: "i-0ba5710000000001",
    enabled: false,
    created: iso(now - day),
    state: "off",
    retries: 0,
  })
  const stories = tunnelStories(now, f)
  stories[3] = new TunnelStory(f.forwards.find((x) => x.id === 3)!)
    .starting(now - 2 * hour)
    .connected(now - 2 * hour + 3_000)
    .client(now - hour)
    .stopped(now - 20 * min, "switched off from the dashboard")
  return withTunnelLogs(f, stories)
}

export default fixture
