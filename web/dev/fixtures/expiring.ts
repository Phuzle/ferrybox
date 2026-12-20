// expiring: the AWS sign-in runs out in minutes, and a key install waits
// for a server password that the dashboard can answer for another 25 s.

import base from "./default"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  const soon = now + 8 * min
  for (const p of f.aws.status.profiles) {
    if (p.kind !== "sso") continue
    p.sign_in_expires = iso(soon)
    p.sign_in_expires_in = 8 * 60
    p.role_expires = iso(now + 3 * min)
    p.role_expires_in = 3 * 60
  }
  for (const s of f.aws.sso) s.token.expires_at = iso(soon)
  f.jobs.unshift({
    id: "j_2",
    action: "install",
    key: "deploy-ed25519",
    key_id: "5e1f0a2b3c4d",
    host: "db-prod",
    state: "waiting-for-you",
    started: iso(now - 95_000),
  })
  f.prompts.push({
    id: "p_1",
    host: "db-prod",
    job: "key install deploy-ed25519",
    kind: "password",
    text: "ubuntu@10.0.4.12's password:",
    state: "waiting",
    created: iso(now - 95_000),
    expires: iso(now + 25_000),
  })
  f.notifications.unshift(
    {
      id: 6,
      kind: "prompt.waiting",
      severity: "warning",
      title: "db-prod is asking for a password",
      body: "key install deploy-ed25519",
      link: "/keys",
      key: "prompt:p_1",
      count: 1,
      createdAt: iso(now - 95_000),
      updatedAt: iso(now - 95_000),
      read: false,
      dismissed: false,
      alerted: true,
    },
    {
      id: 5,
      kind: "aws.session.expiring",
      severity: "warning",
      title: "AWS sign-in expires soon: work",
      body: "In 8 minutes; sign in again to keep using dev and prod-readonly.",
      link: "/aws/sso/work",
      key: "aws:session:expiring:work",
      count: 1,
      createdAt: iso(now - 7 * min),
      updatedAt: iso(now - 7 * min),
      read: false,
      dismissed: false,
      alerted: true,
    }
  )
  return f satisfies Fixture
}

export default fixture
