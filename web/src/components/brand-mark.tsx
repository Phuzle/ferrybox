import { cn } from "@/lib/utils"

// BrandMark is ferrybox's icon A on its dark tile. The colours are the
// brand's own, the same in light and dark mode.
export function BrandMark({ className, ...props }: React.ComponentProps<"svg">) {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true" className={cn("size-8 shrink-0", className)} {...props}>
      <rect width="64" height="64" rx="14" fill="#18181b" />
      <path d="M32 13 L49 21.5 L32 30 L15 21.5 Z" fill="#fafafa" />
      <path d="M15 21.5 L32 30 L32 46 L15 37.5 Z" fill="#a1a1aa" />
      <path d="M49 21.5 L32 30 L32 46 L49 37.5 Z" fill="#d4d4d8" />
      <path
        d="M10 52 q5.5 -4 11 0 t11 0 t11 0 t11 0"
        fill="none"
        stroke="#14b8a6"
        strokeWidth="3.5"
        strokeLinecap="round"
      />
    </svg>
  )
}
