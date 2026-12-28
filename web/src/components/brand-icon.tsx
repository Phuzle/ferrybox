// BrandIcon is a third-party product's own mark, before its name (a git
// host, a runtime, a DNS provider). Lucide stays for ferrybox's own things.
// Colour in pickers ("color"); currentColor in rows. Dark marks always use
// currentColor so they show in dark mode. Sources: src/assets/brands/SOURCES.md.

import { awsMark } from "@/assets/brands/aws"
import { simpleMarks } from "@/assets/brands/simple"
import { cn } from "@/lib/utils"

export type Brand = keyof typeof simpleMarks | "aws"

// Marks whose colour is black or near it.
const dark = new Set<Brand>(["github", "bun", "uptimekuma", "pm2", "aws"])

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
  const title = label ?? (brand === "aws" ? "AWS" : simpleMarks[brand].title)
  const fill =
    color && !dark.has(brand) && brand !== "aws"
      ? `#${simpleMarks[brand].hex}`
      : "currentColor"
  if (brand === "aws")
    return (
      <svg
        role="img"
        aria-label={title}
        viewBox={awsMark.viewBox}
        fill="currentColor"
        className={cn("h-4 w-auto shrink-0", className)}
      >
        {awsMark.paths.map((d, i) => (
          <path key={i} d={d} />
        ))}
      </svg>
    )
  return (
    <svg
      role="img"
      aria-label={title}
      viewBox="0 0 24 24"
      fill={fill}
      className={cn("size-4 shrink-0", className)}
    >
      <path d={simpleMarks[brand].path} />
    </svg>
  )
}
