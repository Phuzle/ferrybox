// expired: the AWS sign-in is gone (AWS routes answer 409 aws_signed_out
// until a sign-in), the SSM tunnel waits for it, and a held password
// prompt is past the dashboard's 2 minutes (answering it is 410 Gone).

import base, { tunnelStories, withTunnelLogs } from "./default"
import { awsLines } from "./tunnel-log"
import { iso, min, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  for (const p of f.aws.status.profiles) {
    if (p.kind !== "sso") continue
    p.healthy = false
    p.needs_sign_in = true
    p.error = "the SSO session has expired; sign in again"
    p.sign_in_expires = iso(now - 20 * min)
    p.sign_in_expires_in = -20 * 60
    delete p.role_expires
    delete p.role_expires_in
    f.aws.signedOut.push(p.profile)
  }
  for (const s of f.aws.sso) s.token = { session: s.name, signed_in: false, expires_at: iso(now - 20 * min) }
  const signIn = "needs AWS sign-in: exit status 255: Error when retrieving token from sso: Token has expired and refresh failed"
  for (const fw of f.forwards) {
    if (fw.via !== "ssm") continue
    fw.state = "needs-aws-sign-in"
    fw.since = undefined
    fw.retries = 6
    fw.lastError = signIn
    fw.lastErrorAt = iso(now - min)
    fw.nextTry = iso(now + min)
  }
  // The tunnel dropped when the sign-in ran out and has failed since,
  // folded into one history entry.
  const stories = tunnelStories(now, f)
  stories[1].dropped(now - 20 * min, awsLines.expired, signIn, 1)
  for (let i = 0; i < 6; i++) stories[1].failed(now - 18 * min + i * 3 * min, awsLines.expired, signIn, 120, i + 2)
  withTunnelLogs(f, stories)
  f.jobs.unshift({
    id: "j_2",
    action: "install",
    key: "deploy-ed25519",
    key_id: "5e1f0a2b3c4d",
    host: "db-prod",
    state: "waiting-for-you",
    started: iso(now - 3 * min),
  })
  // Older than the dashboard window: not listed, and answering it is 410.
  f.prompts.push({
    id: "p_old",
    host: "db-prod",
    job: "key install deploy-ed25519",
    kind: "password",
    text: "ubuntu@10.0.4.12's password:",
    state: "waiting",
    created: iso(now - 3 * min),
    expires: iso(now - min),
  })
  f.notifications.unshift({
    id: 5,
    kind: "aws.session.expired",
    severity: "error",
    title: "AWS sign-in expired: work",
    body: "Sign in again to use dev and prod-readonly.",
    link: "/aws/sso/work",
    key: "aws:session:expired:work",
    count: 1,
    createdAt: iso(now - 20 * min),
    updatedAt: iso(now - 20 * min),
    read: false,
    dismissed: false,
    alerted: true,
  })
  return f satisfies Fixture
}

export default fixture
