// rotation: deploy-ed25519 is half rotated, with a server in every state a
// rotation can wait in (T-90). laptop-rsa can be rotated from the start:
// its server asks for a password first.

import type { Rotation, RotationServer } from "../../src/lib/key-rotation"
import base, { keyList } from "./default"
import { iso, type Fixture, type FixtureFn } from "./types"

const editLines = `
  IdentityFile /Users/you/.ssh/ferrybox/pubkeys/77aa88bb99cc.pub
  IdentityAgent /Users/you/ferrybox/agent.sock
  IdentitiesOnly yes`

const fixture: FixtureFn = (now) => {
  const f = base(now)
  const min = 60_000
  const old = keyList(now)[0]
  const fresh = { ...old, id: "77aa88bb99cc", name: "deploy-ed25519-2", fingerprint: "SHA256:mockdeploy2000000000000000000000000000000", created: iso(now - 20 * min), hosts: ["web-prod"] }
  let id = 0
  const server = (s: Partial<RotationServer> & Pick<RotationServer, "dest" | "state">): RotationServer => ({
    id: ++id,
    kind: "host",
    address: `deploy@${s.dest}.example.com:22`,
    hosts: [{ name: s.dest, source: "ferrybox" }],
    attempts: 1,
    updated: iso(now - 15 * min),
    added: true,
    can_undo: !["done", "skipped", "offline", "elsewhere", "undone", "by-hand"].includes(s.state),
    ...s,
  })
  const rotation: Rotation = {
    id: "r_mock1",
    old: old.id,
    old_name: old.name,
    new: fresh.id,
    new_name: fresh.name,
    state: "active",
    created: iso(now - 20 * min),
    running: false,
    waiting: false,
    servers: [
      server({ dest: "web-prod", state: "done", address: "deploy@203.0.113.10:22", hosts: [{ name: "web-prod", source: "ferrybox" }, { name: "www", source: "config", file: "/Users/you/.ssh/config", line: 31 }] }),
      server({
        dest: "pi",
        state: "needs-edit",
        address: "pi@raspberrypi.local:22",
        hosts: [{ name: "pi", source: "config", file: "/Users/you/.ssh/config", line: 12 }],
        detail: `the new key works here. The old one stays until your ssh config no longer names it for pi (/Users/you/.ssh/config:12). Its lines should be${editLines}\nThen resume. If the old key has leaked, do not wait: "keys uninstall deploy-ed25519 pi" removes it now, and pi stops working until you edit it`,
      }),
      server({ dest: "backup", state: "needs-edit", edited: true, detail: "the new key works here. The old one stays until your ssh config no longer names it for backup" }),
      server({ dest: "staging", state: "offline", address: "deploy@staging.example.com:2222", detail: "dial tcp 198.51.100.7:2222: connect: connection refused; resume when it is back" }),
      server({ dest: "db-prod", state: "failed", step: "proving", address: "ubuntu@10.0.4.12:22 via web-prod", detail: "a login with only the new key did not work, so the old one stays: Permission denied (publickey)", warning: "the server also reads keys from /etc/ssh/keys/ubuntu, which ferrybox does not change" }),
      server({ dest: "deploy@203.0.113.44", kind: "address", state: "by-hand", address: "deploy@203.0.113.44:22", hosts: [], detail: "the old key's line has command=, so change it there yourself, then skip it here" }),
      server({ dest: "github.com", kind: "elsewhere", state: "elsewhere", address: "git@github.com:22", hosts: [{ name: "github.com", source: "config", file: "/Users/you/.ssh/config", line: 3 }], detail: "change the key in its settings page, then skip it here" }),
    ],
  }
  return { ...f, keys: [...f.keys, fresh], rotations: [rotation] } satisfies Fixture
}

export default fixture
