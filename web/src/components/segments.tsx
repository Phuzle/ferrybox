import { cn } from "@/lib/utils"

// Segments picks one of a few, such as the time a chart covers.
export function Segments<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: { id: T; name: string }[]; onPick: (v: T) => void }) {
  return (
    <div role="group" aria-label={label} className="flex h-8 w-fit items-center rounded-lg border p-0.5">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          aria-pressed={o.id === value}
          onClick={() => onPick(o.id)}
          className={cn(
            "h-full rounded-md px-2.5 text-xs font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
            o.id === value && "bg-secondary text-foreground"
          )}
        >
          {o.name}
        </button>
      ))}
    </div>
  )
}
