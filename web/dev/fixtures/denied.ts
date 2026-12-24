// denied: databases are listed with a read-only profile, whose role AWS
// refuses Session Manager (AccessDeniedException on ssm:StartSession).
// billing's tunnel ran as it and is "not-allowed"; prod-admin, in the same
// account, may tunnel. Open tunnel and Change profile show the profile
// picker; a tunnel opened as prod-readonly or dev-readonly is refused too.

import base, { tunnelStories, withTunnelLogs } from "./default"
import { TunnelStory } from "./tunnel-log"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f: Fixture = base(now)
  const checked = iso(now - 2 * min)
  f.aws.status.profiles.push(
    {
      profile: "prod-admin",
      kind: "sso",
      sso_session: "work",
      healthy: true,
      account: "444455556666",
      role: "AdministratorAccess",
      checked_at: checked,
    },
    {
      profile: "dev-readonly",
      kind: "sso",
      sso_session: "work",
      healthy: true,
      account: "111122223333",
      role: "ReadOnly",
      checked_at: checked,
    }
  )
  // Its last check timed out: that is not a refusal.
  Object.assign(f.aws.status.profiles.find((p) => p.profile === "dev-readonly")!, { healthy: false, checked_at: new Date(now).toISOString(), error: "aws sts get-caller-identity: timed out after 20 s" })
  f.aws.status.settings.default_profile = "prod-readonly"
  for (const p of f.aws.status.profiles) p.default = p.profile === "prod-readonly"
  f.aws.accounts.work.profiles["444455556666/AdministratorAccess"] = "prod-admin"
  f.aws.accounts.work.profiles["111122223333/ReadOnly"] = "dev-readonly"
  f.aws.databases["prod-admin"] = f.aws.databases["prod-readonly"]
  f.aws.databases["dev-readonly"] = f.aws.databases.dev
  f.aws.notAllowed = ["prod-readonly", "dev-readonly"]
  const billing = f.aws.databases["prod-readonly"][0]
  f.forwards.push({
    id: 3,
    host: "prod-readonly",
    kind: "L",
    bindAddr: "127.0.0.1",
    bindPort: 25432,
    targetHost: billing.host,
    targetPort: billing.port,
    via: "ssm",
    instance: "i-0ba5710000000001",
    region: "eu-west-1",
    enabled: true,
    created: iso(now - 10 * min),
    state: "not-allowed",
    retries: 1,
    lastError:
      "AWS did not allow profile prod-readonly (role ReadOnly in account 444455556666) to start this tunnel: it may not use ssm:StartSession on instance i-0ba5710000000001. A tunnel needs ssm:StartSession on instance i-0ba5710000000001 and on the document AWS-StartPortForwardingSessionToRemoteHost. Pick a profile whose role allows that.",
    lastErrorAt: iso(now - 9 * min),
  } satisfies Fixture["forwards"][number])
  // Its log has aws's AccessDeniedException; its history the refusal.
  const stories = tunnelStories(now, f)
  const billingTunnel = f.forwards.find((x) => x.id === 3)!
  stories[3] = new TunnelStory(billingTunnel)
    .starting(now - 10 * min)
    .notAllowed(
      now - 9 * min,
      "An error occurred (AccessDeniedException) when calling the StartSession operation: User: arn:aws:sts::444455556666:assumed-role/AWSReservedSSO_ReadOnly_0123456789abcdef/you@example.com is not authorized to perform: ssm:StartSession on resource: arn:aws:ec2:eu-west-1:444455556666:instance/i-0ba5710000000001 because no identity-based policy allows the ssm:StartSession action",
      billingTunnel.lastError!
    )
  return withTunnelLogs(f, stories)
}

export default fixture
