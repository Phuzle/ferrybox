// empty: a fresh install: no hosts, no Include line yet, no keys, no AWS
// config, nothing to notify. Secrets go to files (as with
// FERRYBOX_SECRET_STORE=file, or off macOS), so the Keys screen says so.

import { prefs, signedIn, status, type Fixture, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) =>
  ({
    session: signedIn,
    status: status(now),
    hosts: { hosts: [], link: { linked: false, at_top: false } },
    keys: [],
    sshDir: [],
    secretStore: "file",
    jobs: [],
    prompts: [],
    notifications: [],
    prefs: prefs(),
    aws: {
      status: { profiles: [], settings: {}, warn_minutes_effective: 15 },
      sso: [],
      accounts: {},
      databases: {},
      instances: [],
      signedOut: [],
    },
    forwards: [],
    forwardLogs: {},
    forwardHistory: {},
    installAsks: false,
  }) satisfies Fixture

export default fixture
