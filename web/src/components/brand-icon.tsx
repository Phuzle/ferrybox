// BrandIcon is a third-party product's own mark, before its name (a git
// host, a runtime, a DNS provider). Lucide stays for ferrybox's own things.
// Colour in pickers ("color"); currentColor in rows. Dark marks always use
// currentColor so they show in dark mode. Sources: src/assets/brands/SOURCES.md.

import * as React from "react"

import { route53Mark } from "@/assets/brands/route53"
import { simpleMarks } from "@/assets/brands/simple"
import { cn } from "@/lib/utils"

export type Brand = keyof typeof simpleMarks | "route53"

// Marks whose colour is black or near it.
const dark = new Set<Brand>(["github", "bun", "uptimekuma", "pm2"])

export function BrandIcon({
  brand,
  color,
  className,
  label,
}: {
  brand: Brand
  color?: boolean
  className?: string
  label?: string
}) {
  const id = React.useId()
  if (brand === "route53")
    // In colour: AWS's tile, as drawn. In rows: the shield alone.
    return (
      <svg
        role="img"
        aria-label={label ?? "Amazon Route 53"}
        viewBox={color ? route53Mark.viewBox : "11 11 58 58"}
        className={cn("size-4 shrink-0", color && "rounded-[3px]", className)}
      >
        {color && (
          <>
            <defs>
              <linearGradient id={id} x1="0%" y1="100%" x2="100%" y2="0%">
                <stop stopColor={route53Mark.from} offset="0%" />
                <stop stopColor={route53Mark.to} offset="100%" />
              </linearGradient>
            </defs>
            <rect width="80" height="80" fill={`url(#${id})`} />
          </>
        )}
        <path d={route53Mark.path} fill={color ? "#FFFFFF" : "currentColor"} />
      </svg>
    )
  const m = simpleMarks[brand]
  const fill = color && !dark.has(brand) ? `#${m.hex}` : "currentColor"
  return (
    <svg
      role="img"
      aria-label={label ?? m.title}
      viewBox="0 0 24 24"
      fill={fill}
      className={cn("size-4 shrink-0", className)}
    >
      <path d={m.path} />
    </svg>
  )
}
