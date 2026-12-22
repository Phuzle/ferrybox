import { visibleParts, visibleText } from "@/lib/untrusted"

// UntrustedText shows text that came out of a backup (a file name, a
// symlink's target, a label) as text only, with control, invisible and
// bidi characters written out ("\n", "\u202E") so a name cannot pass for
// another. <bdi> keeps a right-to-left name from reordering what is around
// it, and dir="ltr" keeps its extension at the right end.
export function UntrustedText({ text, className }: { text: string; className?: string }) {
  return (
    <bdi dir="ltr" className={className} title={visibleText(text)}>
      {visibleParts(text).map((p, i) =>
        p.name ? (
          <span key={i} className="rounded-sm bg-muted px-0.5 font-mono text-[0.9em] text-status-slow" title={p.name}>
            {p.text}
          </span>
        ) : (
          p.text
        )
      )}
    </bdi>
  )
}
