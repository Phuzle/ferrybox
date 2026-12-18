// Receipts (docs/protocol.md, section 8): the daemon's signed statement that a
// snapshot is committed, and the checks a client runs on one, in order (8.2).
import { createPublicKey, verify } from "node:crypto";
import { canonical, parseCanonical, type JSONValue } from "./canonical.js";
import { isCanonicalTime, validDigest, validName, validTag } from "./protocol.js";

export const RECEIPT_TYPE = "ferrybox.receipt.v1";
export const RECEIPT_PREFIX = "ferrybox-receipt-v1\n";
export const RECEIPT_MAX_BYTES = 1 << 20;
export const RECEIPT_MAX_SIGNATURES = 8;

export interface Receipt {
  type: string;
  protocol: number;
  tenant: string;
  job: string;
  tag: string;
  manifest: string;
  files: number;
  bytes: number;
  blobs: number;
  committed: string;
  [field: string]: JSONValue;
}

/** What the client committed or asked for: tenant and job always, tag and manifest when known. */
export interface Expect {
  tenant: string;
  job: string;
  tag?: string | undefined;
  manifest?: string | undefined;
}

/**
 * Thrown when a receipt fails a check. code is RECEIPT_KEY_UNTRUSTED when the
 * receipt is otherwise good but no trusted key signed it (offered lists the
 * keys that did), else RECEIPT_INVALID.
 */
export class ReceiptError extends Error {
  override name = "ReceiptError";
  constructor(
    message: string,
    readonly code: "RECEIPT_INVALID" | "RECEIPT_KEY_UNTRUSTED" = "RECEIPT_INVALID",
    readonly offered: string[] = [],
  ) {
    super("receipt: " + message);
  }
}

const FIELDS = ["type", "protocol", "tenant", "job", "tag", "manifest", "files", "bytes", "blobs", "committed"] as const;
const INT_FIELDS = new Set(["protocol", "files", "bytes", "blobs"]);
const KNOWN = new Map(["receipt", "signatures", "key", "signature", ...FIELDS].map((k) => [k.toLowerCase(), k]));
const KEY_RE = /^ed25519:([A-Za-z0-9_-]{43})$/;
const SIG_RE = /^[A-Za-z0-9_-]{86}$/;

const isObject = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === "object" && !Array.isArray(v);

function checkKeys(v: unknown): void {
  if (Array.isArray(v)) {
    for (const e of v) checkKeys(e);
  } else if (isObject(v)) {
    for (const [k, e] of Object.entries(v)) {
      const known = KNOWN.get(k.toLowerCase());
      if (known !== undefined && known !== k) throw new ReceiptError(`key ${JSON.stringify(k)} differs from ${JSON.stringify(known)} only in case`);
      checkKeys(e);
    }
  }
}

/** Decodes unpadded base64url strictly: the text must be what encoding the bytes gives back. */
function strictBase64url(s: string, bytes: number): Buffer | undefined {
  const b = Buffer.from(s, "base64url");
  return b.length === bytes && b.toString("base64url") === s ? b : undefined;
}

/** Whether s is a well-formed receipt key id: "ed25519:" and 32 bytes of unpadded base64url. */
export function validKeyId(s: unknown): s is string {
  if (typeof s !== "string") return false;
  const m = KEY_RE.exec(s);
  return m !== null && strictBase64url(m[1]!, 32) !== undefined;
}

/**
 * Verifies a commit or snapshot response body (section 8.2) against what the
 * client expects, trusting the receipt keys in trusted. Returns the receipt,
 * or throws ReceiptError.
 */
export function verifyReceipt(body: Uint8Array, want: Expect, trusted: readonly string[]): Receipt {
  if (!want.tenant || !want.job) throw new ReceiptError("the caller must say which tenant and job it expects");
  if (trusted.length === 0) throw new ReceiptError("no trusted keys", "RECEIPT_KEY_UNTRUSTED");
  if (body.length > RECEIPT_MAX_BYTES) throw new ReceiptError(`${body.length} bytes, over the ${RECEIPT_MAX_BYTES} limit`);
  let top: JSONValue;
  try {
    top = parseCanonical(body);
  } catch (e) {
    throw new ReceiptError((e as Error).message);
  }
  checkKeys(top);
  if (!isObject(top)) throw new ReceiptError("body is not an object");
  const r = top.receipt;
  if (!isObject(r)) throw new ReceiptError("no receipt object");
  for (const f of FIELDS) {
    if (!(f in r)) throw new ReceiptError(`missing field ${JSON.stringify(f)}`);
    const v = r[f];
    if (INT_FIELDS.has(f) ? typeof v !== "number" || !Number.isSafeInteger(v) : typeof v !== "string") {
      throw new ReceiptError(`field ${JSON.stringify(f)} has the wrong type`);
    }
  }
  const rc = r as Receipt;
  if (rc.type !== RECEIPT_TYPE) throw new ReceiptError(`type ${JSON.stringify(rc.type)}, want ${JSON.stringify(RECEIPT_TYPE)}`);
  if (rc.protocol !== 1) throw new ReceiptError(`protocol ${rc.protocol}, want 1`);
  if (!validName(rc.tenant) || !validName(rc.job)) throw new ReceiptError("bad tenant or job");
  if (!validTag(rc.tag) || rc.tag === "latest") throw new ReceiptError(`bad tag ${JSON.stringify(rc.tag)}`);
  if (!validDigest(rc.manifest)) throw new ReceiptError(`bad manifest ${JSON.stringify(rc.manifest)}`);
  if (rc.files < 0 || rc.bytes < 0 || rc.blobs < 0) throw new ReceiptError("negative count");
  if (!isCanonicalTime(rc.committed)) throw new ReceiptError(`committed ${JSON.stringify(rc.committed)} is not a canonical UTC time`);
  if (rc.tenant !== want.tenant) throw new ReceiptError(`for tenant ${rc.tenant}, want ${want.tenant}`);
  if (rc.job !== want.job) throw new ReceiptError(`for job ${rc.job}, want ${want.job}`);
  if (want.tag && rc.tag !== want.tag) throw new ReceiptError(`for tag ${rc.tag}, want ${want.tag}`);
  if (want.manifest && rc.manifest !== want.manifest) throw new ReceiptError(`for manifest ${rc.manifest}, want ${want.manifest}`);

  const sigs = top.signatures;
  if (!Array.isArray(sigs) || sigs.length < 1 || sigs.length > RECEIPT_MAX_SIGNATURES) {
    throw new ReceiptError(`want 1 to ${RECEIPT_MAX_SIGNATURES} signatures`);
  }
  const msg = Buffer.from(RECEIPT_PREFIX + canonical(r), "utf8");
  const trust = new Set(trusted);
  const seen = new Set<string>();
  let good = 0;
  for (const s of sigs) {
    if (!isObject(s) || !validKeyId(s.key)) throw new ReceiptError(`bad signature key ${JSON.stringify(isObject(s) ? s.key : s)}`);
    if (seen.has(s.key)) throw new ReceiptError(`two signatures by ${s.key}`);
    seen.add(s.key);
    if (!trust.has(s.key)) continue;
    const sig = typeof s.signature === "string" && SIG_RE.test(s.signature) ? strictBase64url(s.signature, 64) : undefined;
    const pub = createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x: s.key.slice(8) }, format: "jwk" });
    if (sig === undefined || !verify(null, msg, pub, sig)) throw new ReceiptError(`bad signature by ${s.key}`);
    good++;
  }
  if (good === 0) throw new ReceiptError("no signature by a trusted key", "RECEIPT_KEY_UNTRUSTED", [...seen]);
  return rc;
}

/** Parses a comma-separated list of receipt keys (FERRYBOX_RECEIPT_KEYS), refusing malformed ones. */
export function parseKeyList(s: string): string[] {
  const keys = s.split(",").map((k) => k.trim()).filter((k) => k !== "");
  for (const k of keys) if (!validKeyId(k)) throw new Error(`receipt key ${JSON.stringify(k)}: want ed25519:<43 base64url characters>`);
  return keys;
}
