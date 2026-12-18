// Canonical JSON (docs/protocol.md, section 4.1): the subset of RFC 8785 that
// manifests and receipts are hashed and signed in.

/** A value canonical JSON can hold. */
export type JSONValue = string | number | boolean | JSONValue[] | { [key: string]: JSONValue };

/** Thrown for a value or document that is not canonical JSON. */
export class CanonicalError extends Error {
  override name = "CanonicalError";
}

const fatal = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });
const encoder = new TextEncoder();

/**
 * Encodes v as canonical JSON text: keys sorted, no whitespace, safe
 * integers only, no null, well-formed strings, ASCII keys.
 */
export function canonical(v: unknown): string {
  switch (typeof v) {
    case "boolean":
      return v ? "true" : "false";
    case "number":
      if (!Number.isSafeInteger(v)) throw new CanonicalError(`number ${v} is not a safe integer`);
      return Object.is(v, -0) ? "0" : String(v);
    case "string":
      if (!v.isWellFormed()) throw new CanonicalError("string is not well-formed Unicode");
      return JSON.stringify(v);
    case "object": {
      if (v === null) throw new CanonicalError("null is not allowed; leave the member out");
      if (Array.isArray(v)) return "[" + v.map(canonical).join(",") + "]";
      const obj = v as Record<string, unknown>;
      const keys = Object.keys(obj).filter((k) => obj[k] !== undefined);
      for (const k of keys) {
        if (!/^[\x00-\x7f]*$/.test(k)) throw new CanonicalError(`key ${JSON.stringify(k)} is not ASCII`);
      }
      keys.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)); // ASCII: code unit order is byte order
      return "{" + keys.map((k) => JSON.stringify(k) + ":" + canonical(obj[k])).join(",") + "}";
    }
    default:
      throw new CanonicalError(`${typeof v} cannot be encoded`);
  }
}

/** canonical(v) as UTF-8 bytes. */
export const canonicalBytes = (v: unknown): Uint8Array => encoder.encode(canonical(v));

/**
 * Parses bytes that must be canonical JSON, byte for byte: encode(parse(b))
 * equals b. Throws CanonicalError otherwise. This is what makes the lenient
 * JSON.parse strict (it catches 1e0, -0.0, duplicate keys, a BOM, …).
 */
export function parseCanonical(bytes: Uint8Array): JSONValue {
  let text: string;
  try {
    text = fatal.decode(bytes);
  } catch {
    throw new CanonicalError("not valid UTF-8");
  }
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch (e) {
    throw new CanonicalError(`not JSON: ${(e as Error).message}`);
  }
  let again: string;
  try {
    again = canonical(v);
  } catch (e) {
    throw new CanonicalError((e as Error).message);
  }
  if (again !== text) throw new CanonicalError("not canonical JSON (whitespace, key order, number form or escapes)");
  return v as JSONValue;
}

/** Whether bytes are canonical JSON. */
export function isCanonical(bytes: Uint8Array): boolean {
  try {
    parseCanonical(bytes);
    return true;
  } catch {
    return false;
  }
}
