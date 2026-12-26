import * as React from "react"

// useListKeys is a list one picks from with the keyboard while the focus
// stays on its search, or on the list itself: the arrows, Home and End move,
// Enter picks. ids are what is shown, in order.
export function useListKeys(ids: string[], first: string | undefined, onPick: (id: string) => void) {
  const base = React.useId()
  const [active, setActive] = React.useState(first)
  const at = active !== undefined && ids.includes(active) ? active : ids[0]
  const optionId = (id: string) => `${base}-${ids.indexOf(id)}`
  // The one it begins with may be far down.
  const begin = React.useRef(at === undefined ? "" : optionId(at))
  React.useEffect(() => {
    document.getElementById(begin.current)?.scrollIntoView({ block: "nearest" })
  }, [])
  const move = (id: string | undefined) => {
    if (id === undefined) return
    setActive(id)
    document.getElementById(optionId(id))?.scrollIntoView({ block: "nearest" })
  }
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.nativeEvent.isComposing || e.metaKey || e.ctrlKey || e.altKey || !ids.length) return
    const i = ids.indexOf(at!)
    const typing = e.currentTarget instanceof HTMLInputElement
    if (e.key === "ArrowDown") move(ids[(i + 1) % ids.length])
    else if (e.key === "ArrowUp") move(ids[(i - 1 + ids.length) % ids.length])
    else if (e.key === "Home" && !typing) move(ids[0])
    else if (e.key === "End" && !typing) move(ids.at(-1))
    else if (e.key === "Enter" || (e.key === " " && !typing)) onPick(at!)
    else return
    e.preventDefault()
  }
  return {
    active: at,
    // keys go on what has the focus.
    keys: { onKeyDown, "aria-controls": base, "aria-activedescendant": at === undefined ? undefined : optionId(at) },
    // It scrolls, which would make it a stop of its own for Tab.
    list: { id: base, role: "listbox" as const, tabIndex: -1 },
    option: (id: string) => ({ id: optionId(id), role: "option" as const, onMouseMove: () => id !== at && setActive(id) }),
  }
}
