import * as React from "react"

// openerNow is what had the focus as a dialog opened. An item of a menu is
// gone by the end, so its menu's button stands for it.
function openerNow(): HTMLElement | null {
  const e = document.activeElement as HTMLElement | null
  const button = e?.closest("[role=menu]")?.getAttribute("aria-labelledby")
  return button ? document.getElementById(button) : e
}

function Remember({ openerRef }: { openerRef: React.RefObject<HTMLElement | null> }) {
  // As it renders: a field with autoFocus has the focus right after.
  const [opener] = React.useState(openerNow)
  React.useLayoutEffect(() => {
    openerRef.current = opener
  }, [openerRef, opener])
  return null
}

// useOpener gives the focus back to what opened a dialog. Radix does so only
// for its own Trigger, and most dialogs here are opened by state.
export function useOpener(onCloseAutoFocus?: (e: Event) => void) {
  const opener = React.useRef<HTMLElement>(null)
  return {
    remember: <Remember openerRef={opener} />,
    onCloseAutoFocus: (e: Event) => {
      onCloseAutoFocus?.(e)
      const to = opener.current
      if (e.defaultPrevented || !to?.isConnected || to === document.body) return
      e.preventDefault()
      to.focus()
    },
  }
}
