// Text that came out of a backup (file names, symlink targets, labels, the
// client's name) is untrusted: any Unicode, control characters included. A
// name can hold a newline, or a bidi override that makes "gpj.exe" read
// "exe.jpg". visibleParts splits such text so the characters that hide or
// reorder it can be shown for what they are (components/untrusted-text);
// visibleText is the same as one string, for toasts, tooltips and labels.

export type TextPart = {
  text: string
  // name says what the character is, for a part that stands for one
  // ("line feed", "U+202E right-to-left override").
  name?: string
}

const names: Record<number, [string, string]> = {
  0x00: ["\\0", "null"],
  0x07: ["\\a", "bell"],
  0x08: ["\\b", "backspace"],
  0x09: ["\\t", "tab"],
  0x0a: ["\\n", "line feed"],
  0x0d: ["\\r", "carriage return"],
  0x1b: ["\\e", "escape"],
  0x7f: ["\\x7f", "delete"],
}

const formats: Record<number, string> = {
  0x00ad: "soft hyphen",
  0x061c: "Arabic letter mark",
  0x180e: "Mongolian vowel separator",
  0x200b: "zero width space",
  0x200c: "zero width non-joiner",
  0x200d: "zero width joiner",
  0x200e: "left-to-right mark",
  0x200f: "right-to-left mark",
  0x2028: "line separator",
  0x2029: "paragraph separator",
  0x202a: "left-to-right embedding",
  0x202b: "right-to-left embedding",
  0x202c: "pop directional formatting",
  0x202d: "left-to-right override",
  0x202e: "right-to-left override",
  0x2066: "left-to-right isolate",
  0x2067: "right-to-left isolate",
  0x2068: "first strong isolate",
  0x2069: "pop directional isolate",
  0xfeff: "zero width no-break space",
}

const hex = (cp: number) => cp.toString(16).toUpperCase().padStart(4, "0")

// special is how a character that would not show is written, or undefined
// for one that shows as itself.
function special(cp: number): { text: string; name: string } | undefined {
  const known = names[cp]
  if (known) return { text: known[0], name: known[1] }
  if (cp < 0x20 || (cp >= 0x80 && cp < 0xa0)) return { text: `\\x${cp.toString(16).padStart(2, "0")}`, name: "control character" }
  if (cp >= 0xd800 && cp <= 0xdfff) return { text: `\\u${hex(cp)}`, name: "half of a surrogate pair" }
  const f = formats[cp]
  if (f || (cp >= 0x2060 && cp <= 0x206f) || (cp >= 0xe0000 && cp <= 0xe0fff))
    return { text: cp > 0xffff ? `\\u{${hex(cp)}}` : `\\u${hex(cp)}`, name: `U+${hex(cp)} ${f ?? "invisible character"}` }
  return undefined
}

// A zero width joiner inside an emoji (a family, a flag) is part of it.
// Both are tested on one character. Alternatives, not a class: the desktop
// app's Chromium does not match an emoji with one class of the three.
const emojiEnd = /^(?:\p{Extended_Pictographic}|\p{Emoji_Modifier}|\uFE0F)/u
const emojiStart = /^\p{Extended_Pictographic}/u

// visibleParts splits s into plain text and characters written out. A
// space at either end, which no one would see, is written "\x20".
export function visibleParts(s: string): TextPart[] {
  const out: TextPart[] = []
  let plain = ""
  const chars = Array.from(s)
  const lead = chars.findIndex((c) => c !== " ")
  let tail = chars.length
  while (tail > 0 && chars[tail - 1] === " ") tail--
  chars.forEach((c, i) => {
    let x = special(c.codePointAt(0)!)
    if (c === "\u200d" && emojiEnd.test(chars[i - 1] ?? "") && emojiStart.test(chars[i + 1] ?? "")) x = undefined
    if (c === " " && (lead < 0 || i < lead || i >= tail)) x = { text: "\\x20", name: "space" }
    if (!x) {
      plain += c
      return
    }
    if (plain) out.push({ text: plain })
    plain = ""
    out.push(x)
  })
  if (plain) out.push({ text: plain })
  return out
}

export function visibleText(s: string): string {
  return visibleParts(s)
    .map((p) => p.text)
    .join("")
}
