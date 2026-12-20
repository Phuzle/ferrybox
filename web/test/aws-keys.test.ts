// Static AWS keys in the Keychain (T-44): the labels the profile pages
// show, and the rules the move dialog follows.

import { describe, expect, test } from "bun:test"

import { actionLabel } from "@/lib/aws-history"
import {
  canApplyKeys,
  keysKeys,
  keysLabel,
  keysShort,
  keysState,
  keysToast,
  shortPath,
  storeLabel,
  type KeysResult,
} from "@/lib/aws-keys"

describe("keys state and labels", () => {
  test("where a profile's keys are", () => {
    expect(keysState(undefined)).toBeUndefined()
    expect(keysState({})).toBeUndefined()
    expect(keysState({ keys: "plaintext" })).toBe("plaintext")
    expect(keysState({ keys: "ferrybox" })).toBe("ferrybox")
  })

  test("labels", () => {
    expect(keysLabel({ keys: "ferrybox", keys_file: "/Users/me/.aws/credentials" })).toBe("In the Keychain (via ferrybox)")
    expect(keysLabel({ keys: "plaintext", keys_file: "/Users/me/.aws/credentials" })).toBe("Plaintext in ~/.aws/credentials")
    expect(keysLabel({ keys: "plaintext" })).toBe("Plaintext in the AWS files")
    expect(keysLabel({})).toBeUndefined()
    expect(keysShort({ keys: "plaintext" })).toBe("plaintext keys")
    expect(keysShort({ keys: "ferrybox" })).toBe("keys in Keychain")
    expect(keysShort(undefined)).toBeUndefined()
  })

  test("short paths", () => {
    expect(shortPath("/Users/me/.aws/config")).toBe("~/.aws/config")
    expect(shortPath("/home/me/.aws/credentials")).toBe("~/.aws/credentials")
    expect(shortPath("/etc/aws/credentials")).toBe("/etc/aws/credentials")
    expect(shortPath(undefined)).toBe("")
  })

  test("store names", () => {
    expect(storeLabel("keychain")).toBe("the Keychain")
    expect(storeLabel("file")).toBe("ferrybox's secret files")
  })

  test("history actions", () => {
    expect(actionLabel("keys.move")).toBe("Moved keys to the Keychain")
    expect(actionLabel("keys.restore")).toBe("Put keys back in the file")
  })
})

describe("the dialog's rules", () => {
  test("confirm only an unblocked preview with a token", () => {
    expect(canApplyKeys(undefined)).toBe(false)
    expect(canApplyKeys({ confirm: "t" })).toBe(true)
    expect(canApplyKeys({ confirm: "t", blocked: "already moved" })).toBe(false)
    expect(canApplyKeys({})).toBe(false)
  })

  test("routes escape the profile", () => {
    expect(keysKeys.preview("my prod", "move")).toBe("/v1/aws/profiles/my%20prod/keys/move")
    expect(keysKeys.preview("dev", "restore")).toBe("/v1/aws/profiles/dev/keys/restore")
  })

  test("toast", () => {
    const res: KeysResult = {
      done: true,
      action: "move",
      profile: "legacy",
      file: "/Users/me/.aws/credentials",
      summary: "Moved the keys of profile legacy to the Keychain",
      backup: "/Users/me/.aws/ferrybox/backups/credentials-1",
    }
    expect(keysToast(res)).toEqual({
      title: "Moved the keys of profile legacy to the Keychain",
      description: "Backup: /Users/me/.aws/ferrybox/backups/credentials-1",
    })
    expect(keysToast({ ...res, action: "restore", summary: "", backup: undefined })).toEqual({
      title: "Put the keys of legacy back",
      description: undefined,
    })
  })
})
