import * as React from "react"
import { MinusIcon } from "lucide-react"

import { Checkbox } from "@/components/ui/checkbox"

// SelectAllCheckbox is a table header's "select all": checked when every row
// is, a dash when only some are. The stock checkbox draws its check mark in
// the mixed state too, so here it is hidden and a dash drawn over it.
export function SelectAllCheckbox({
  all,
  some,
  ...props
}: Omit<React.ComponentProps<typeof Checkbox>, "checked"> & {
  all: boolean
  some: boolean
}) {
  const mixed = !all && some
  return (
    <span className="relative inline-flex align-middle">
      <Checkbox
        checked={all ? true : mixed ? "indeterminate" : false}
        className="data-[state=indeterminate]:border-primary data-[state=indeterminate]:bg-primary data-[state=indeterminate]:text-primary-foreground dark:data-[state=indeterminate]:bg-primary data-[state=indeterminate]:[&_svg]:invisible"
        {...props}
      />
      {mixed && (
        <MinusIcon
          aria-hidden
          className="pointer-events-none absolute inset-0 m-auto size-3.5 text-primary-foreground"
        />
      )}
    </span>
  )
}
