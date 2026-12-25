// Our own drawings: a small harbour seen from above, for pages with little in
// them. One hand draws all of it: everything is made of the few solids below,
// at one angle, with one line, in the theme's quiet tones and one teal (the
// brand's own crate and wave, see brand-mark). Decoration only: a screen
// reader skips them.
//
// x runs to the lower right, y to the lower left and z up, from the middle of
// the picture. Things further back come first.

import * as React from "react"

import { cn } from "@/lib/utils"

type V3 = [x: number, y: number, z: number]
type V2 = [x: number, y: number]

// ---- the solids

const at = ([x, y, z]: V3): V2 => [120 + x - y, 100 + (x + y) / 2 - z]
const poly = (...ps: V3[]) => ps.map((p) => at(p).join()).join(" ")

// A tone is a solid's top, its left side and its right side.
type Tone = "plain" | "teal" | "deep" | "ground"
const shade = (t: Tone, side: "top" | "left" | "right") => `var(--ill-${t}-${side})`

function Box({ p: [x, y, z], s: [w, d, h], tone = "plain" }: { p: V3; s: V3; tone?: Tone }) {
  return (
    <>
      <polygon points={poly([x, y + d, z + h], [x + w, y + d, z + h], [x + w, y + d, z], [x, y + d, z])} fill={shade(tone, "left")} />
      <polygon points={poly([x + w, y, z + h], [x + w, y + d, z + h], [x + w, y + d, z], [x + w, y, z])} fill={shade(tone, "right")} />
      <polygon points={poly([x, y, z + h], [x + w, y, z + h], [x + w, y + d, z + h], [x, y + d, z + h])} fill={shade(tone, "top")} />
    </>
  )
}

// Prism is a solid of any outline (its corners in order, seen from above),
// a little narrower at its foot if asked: a hull.
function Prism({ outline, z, h, tone = "plain", foot = 0 }: { outline: V2[]; z: number; h: number; tone?: Tone; foot?: number }) {
  const cx = outline.reduce((a, p) => a + p[0], 0) / outline.length
  const cy = outline.reduce((a, p) => a + p[1], 0) / outline.length
  const low = outline.map(([x, y]): V2 => [x + (cx - x) * foot, y + (cy - y) * foot])
  return (
    <>
      {outline.map((a, i) => {
        const n = (i + 1) % outline.length
        const b = outline[n]
        const [nx, ny] = [b[1] - a[1], a[0] - b[0]]
        if (nx + ny <= 0) return null
        return <polygon key={i} points={poly([...a, z + h], [...b, z + h], [...low[n], z], [...low[i], z])} fill={shade(tone, ny > nx ? "left" : "right")} />
      })}
      <polygon points={poly(...outline.map((p): V3 => [...p, z + h]))} fill={shade(tone, "top")} />
    </>
  )
}

function Round({ p, r, h, tone = "plain", foot = r }: { p: V3; r: number; h: number; tone?: Tone; foot?: number }) {
  const [x, y] = at(p)
  const [a, b] = [r * Math.SQRT2, foot * Math.SQRT2]
  return (
    <>
      <path d={`M${x - a} ${y - h}L${x - b} ${y}A${b} ${b / 2} 0 0 0 ${x + b} ${y}L${x + a} ${y - h}Z`} fill={shade(tone, "right")} />
      <path d={`M${x - a} ${y - h}L${x - b} ${y}A${b} ${b / 2} 0 0 0 ${x - b * 0.3} ${y + b * 0.477}L${x - a * 0.3} ${y - h + a * 0.477}Z`} fill={shade(tone, "left")} stroke="none" />
      <path d={`M${x - a} ${y - h}L${x - b} ${y}A${b} ${b / 2} 0 0 0 ${x + b} ${y}L${x + a} ${y - h}`} fill="none" />
      <ellipse cx={x} cy={y - h} rx={a} ry={a / 2} fill={shade(tone, "top")} />
    </>
  )
}

// On is a flat drawing laid on a solid: on its top, or on one of the two
// sides one sees (from that side's upper left corner).
function On({ side, p, children, ...props }: { side: "top" | "left" | "right"; p: V3 } & Omit<React.ComponentProps<"g">, "p">) {
  const [x, y] = at(p)
  const m = { top: "1 .5 -1 .5", left: "1 .5 0 1", right: "1 -.5 0 1" }[side]
  return (
    <g transform={`matrix(${m} ${x} ${y})`} {...props}>
      {children}
    </g>
  )
}

// Slab is a flat shape (a path) with a thickness, lying on something.
function Slab({ d, p: [x, y, z], h, tone = "plain", turn = 0 }: { d: string; p: V3; h: number; tone?: Tone; turn?: number }) {
  const path = (fill: string, stroke?: string) => <path d={d} fill={fill} stroke={stroke} fillRule="evenodd" transform={turn ? `rotate(${turn})` : undefined} />
  return (
    <>
      {Array.from({ length: h }, (_, i) => (
        <On key={i} side="top" p={[x, y, z + i]}>
          {path(shade(tone, "left"), i === 0 ? undefined : shade(tone, "left"))}
        </On>
      ))}
      <On side="top" p={[x, y, z + h]}>
        {path(shade(tone, "top"))}
      </On>
    </>
  )
}

const rounded = (a: number, b: number, r: number) => `M${-a + r} ${-b}H${a - r}A${r} ${r} 0 0 1 ${a} ${-b + r}V${b - r}A${r} ${r} 0 0 1 ${a - r} ${b}H${-a + r}A${r} ${r} 0 0 1 ${-a} ${b - r}V${-b + r}A${r} ${r} 0 0 1 ${-a + r} ${-b}Z`

// Quay is the ground things stand on, with the water around it.
function Quay({ a = 42, b = a, x = 0, y = 0, h = 7, water = true }: { a?: number; b?: number; x?: number; y?: number; h?: number; water?: boolean }) {
  return (
    <>
      {water && (
        <On side="top" p={[x, y, -h]} fill="none" stroke="var(--ill-water)" className="ill-fine">
          <path d={rounded(a + 16, b + 16, 20)} strokeDasharray="26 9 60 12" opacity=".45" />
          <path d={rounded(a + 8, b + 8, 14)} strokeDasharray="70 10 34 8" />
        </On>
      )}
      <Slab d={rounded(a, b, 7)} p={[x, y, -h]} h={h} tone="ground" />
    </>
  )
}

// Wave is the brand's wave, on the water.
function Wave({ p, n = 3 }: { p: V3; n?: number }) {
  const [x, y] = at(p)
  return <path d={`M${x} ${y}q4 -3.5 8 0${"t8 0".repeat(n - 1)}`} fill="none" stroke="var(--ill-water)" />
}

const Lamp = ({ x, y, on = true }: { x: number; y: number; on?: boolean }) => <circle cx={x} cy={y} r="1.7" fill={on ? "var(--ill-light)" : "var(--ill-deep-top)"} stroke="none" />

// Tower is a host: a stack of units with their slots and lights.
function Tower({ p: [x, y, z], units, w = 24, d = 24, u = 13 }: { p: V3; units: boolean[]; w?: number; d?: number; u?: number }) {
  return units.map((on, i) => (
    <React.Fragment key={i}>
      <Box p={[x, y, z + i * u]} s={[w, d, u]} />
      <On side="left" p={[x, y + d, z + (i + 1) * u]}>
        <Lamp x={5} y={u / 2} on={on} />
        <path d={`M10 ${u / 2}H${w - 5}`} fill="none" className="ill-soft" />
      </On>
      <On side="right" p={[x + w, y + d, z + (i + 1) * u]} className="ill-soft ill-fine" fill="none">
        <path d={`M5 ${u / 2 - 1.8}H${d - 5}M5 ${u / 2 + 1.8}H${d - 5}`} />
      </On>
    </React.Fragment>
  ))
}

// Crate is a box with its two boards and, on one side, a mark.
function Crate({ p: [x, y, z], s = 20, tone = "plain" }: { p: V3; s?: number; tone?: Tone }) {
  return (
    <>
      <Box p={[x, y, z]} s={[s, s, s]} tone={tone} />
      <On side="left" p={[x, y + s, z + s]} className="ill-soft" fill="none">
        <path d={`M0 ${s * 0.28}H${s}M0 ${s * 0.72}H${s}`} />
      </On>
      <On side="right" p={[x + s, y + s, z + s]} className="ill-soft" fill="none">
        <path d={`M0 ${s * 0.28}H${s}M0 ${s * 0.72}H${s}`} />
      </On>
      <On side="top" p={[x, y, z + s]} className="ill-soft ill-fine" fill="none">
        <path d={`M${s * 0.5} 0V${s}`} />
      </On>
    </>
  )
}

// Ferry heads for the lower right; what it carries goes on its deck.
function Ferry({ p: [x, y, z], children }: { p: V3; children?: React.ReactNode }) {
  const deck: V2[] = [[0, 0], [54, 0], [74, 13], [54, 26], [0, 26]]
  const move = (o: V2[]) => o.map(([a, b]): V2 => [a + x, b + y])
  return (
    <>
      <Prism outline={move(deck)} z={z} h={5} foot={0.05} tone="teal" />
      <Prism outline={move(deck)} z={z + 5} h={8} />
      <Box p={[x + 4, y + 4, z + 13]} s={[18, 18, 13]} />
      <On side="left" p={[x + 4, y + 22, z + 26]}>
        {[2.5, 7.5, 12.5].map((a) => <rect key={a} x={a} y="3.5" width="3.2" height="4" rx=".8" fill="var(--ill-light)" stroke="none" />)}
      </On>
      <On side="right" p={[x + 22, y + 22, z + 26]}>
        {[2.5, 7.5, 12.5].map((a) => <rect key={a} x={a} y="3.5" width="3.2" height="4" rx=".8" fill="var(--ill-light)" stroke="none" />)}
      </On>
      <Round p={[x + 12, y + 12, z + 26]} r={3.6} h={11} tone="teal" />
      {children}
    </>
  )
}

function Bollard({ p }: { p: V3 }) {
  return (
    <>
      <Round p={p} r={2.6} h={6} tone="deep" />
      <Round p={[p[0], p[1], p[2] + 6]} r={3.8} h={2.4} tone="deep" />
    </>
  )
}

function Lighthouse({ p: [x, y, z] }: { p: V3 }) {
  return (
    <>
      <Round p={[x, y, z]} r={8.5} h={4} />
      <Round p={[x, y, z + 4]} r={6.2} foot={7} h={13} />
      <Round p={[x, y, z + 17]} r={5.4} foot={6.2} h={12} tone="teal" />
      <Round p={[x, y, z + 29]} r={4.6} foot={5.4} h={13} />
      <Round p={[x, y, z + 42]} r={6.4} h={2} />
      <Round p={[x, y, z + 44]} r={3.4} h={8} tone="teal" />
      <Round p={[x, y, z + 52]} r={0.6} foot={5} h={7} tone="deep" />
    </>
  )
}

const keyPath = "M11.9 -3.6H52V9H45.5V3.6H41V7.4H34.5V3.6H11.9A12.5 12.5 0 1 1 11.9 -3.6ZM5.6 0A5.6 5.6 0 1 0 -5.6 0A5.6 5.6 0 1 0 5.6 0Z"

// ---- the drawings

type Drawing = {
  draw: () => React.ReactNode
  // spot is the part a small picture shows.
  spot: [x: number, y: number, w: number]
}

const drawings = {
  // A key on its hook board, and one lent out.
  keys: {
    spot: [58, 36, 124],
    draw: () => (
      <>
        <Quay />
        <Box p={[-34, -30, 0]} s={[62, 7, 44]} />
        <On side="left" p={[-34, -23, 44]} className="ill-soft" fill="none">
          <path d="M5 6H57V38H5Z" />
        </On>
        <On side="left" p={[-34, -23, 44]}>
          {[17, 31, 45].map((x) => <circle key={x} cx={x} cy="12" r="1.6" fill="var(--ill-deep-top)" stroke="none" />)}
          <g transform="translate(17 18) rotate(90) scale(.42)" fill="var(--ill-plain-top)"><path d={keyPath} fillRule="evenodd" /></g>
          <g transform="translate(45 18) rotate(90) scale(.42)" fill="var(--ill-plain-top)"><path d={keyPath} fillRule="evenodd" /></g>
        </On>
        <Slab d={keyPath} p={[-16, 16, 0]} h={5} tone="teal" />
      </>
    ),
  },
  // Three hosts on one quay, their lights on.
  hosts: {
    spot: [56, 16, 128],
    draw: () => (
      <>
        <Quay />
        <Tower p={[-30, -30, 0]} units={[true, true, true, true]} />
        <Tower p={[6, -28, 0]} units={[true, true]} />
        <Tower p={[-28, 8, 0]} units={[true, false, true]} />
        <Box p={[10, 12, 0]} s={[18, 18, 6]} tone="teal" />
      </>
    ),
  },
  // A pipe under the water, from one quay to another.
  tunnels: {
    spot: [40, 30, 160],
    draw: () => {
      const [ax, ay] = at([-34, 0, 5])
      const [bx, by] = at([34, 0, 5])
      return (
        <>
          <Quay a={20} b={26} x={-46} />
          <Quay a={20} b={26} x={46} />
          <Tower p={[-62, -14, 0]} units={[true, true, true]} />
          <path d={`M${ax} ${ay}L${bx} ${by}`} className="ill-pipe" stroke="var(--ill-line)" strokeWidth="13" />
          <path d={`M${ax} ${ay}L${bx} ${by}`} className="ill-pipe" stroke="var(--ill-teal-right)" strokeWidth="10.4" />
          <path d={`M${ax} ${ay - 2.6}L${bx} ${by - 2.6}`} className="ill-pipe" stroke="var(--ill-teal-top)" strokeWidth="3" />
          <Round p={[50, 6, 0]} r={11} h={9} />
          <Round p={[50, 6, 9]} r={11} h={9} />
          <Round p={[50, 6, 18]} r={11} h={9} />
        </>
      )
    },
  },
  // Every app has a crate of its own.
  apps: {
    spot: [60, 26, 120],
    draw: () => (
      <>
        <Quay />
        <Crate p={[-32, -30, 0]} s={28} />
        <Crate p={[4, -26, 0]} s={22} tone="teal" />
        <Crate p={[-28, 8, 0]} s={22} />
        <Crate p={[-27, -25, 28]} s={18} />
        <Crate p={[6, 10, 0]} s={16} />
      </>
    ),
  },
  // The ferry, tied to a host.
  connections: {
    spot: [44, 26, 152],
    draw: () => (
      <>
        <Quay a={44} b={18} y={-26} />
        <Tower p={[-36, -40, 0]} units={[true, true, true]} />
        <Box p={[2, -38, 0]} s={[14, 14, 8]} />
        <Bollard p={[-4, -14, 0]} />
        <Bollard p={[34, -14, 0]} />
        <Ferry p={[-26, 10, -10]}>
          <Crate p={[4, 16, 3]} s={12} />
        </Ferry>
        <Rope from={[-4, -14, 5]} to={[-10, 12, 5]} />
        <Rope from={[34, -14, 5]} to={[36, 16, 5]} />
        <Wave p={[-34, 48, -10]} />
        <Wave p={[34, 44, -10]} n={2} />
      </>
    ),
  },
  // One run is one trip.
  runs: {
    spot: [36, 40, 126],
    draw: () => (
      <g transform="translate(-21 -19) scale(1.2)">
        <g className="ill-fine">
          <On side="top" p={[0, 0, -8]} fill="none" stroke="var(--ill-water)">
            <path d="M-62 -14C-34 -50 20 -44 60 -34" strokeDasharray="5 6" />
          </On>
          <Buoy p={[-60, -12, -8]} />
          <Buoy p={[58, -36, -8]} teal />
        </g>
        <On side="top" p={[0, 0, -8]} fill="none" stroke="var(--ill-water)">
          <path d="M-52 24H-24M-60 14H-30M-48 34H-32" />
        </On>
        <Ferry p={[-26, -6, -8]}>
          <Crate p={[2, -2, 5]} s={12} tone="teal" />
          <Crate p={[2, 9, 5]} s={9} />
          <Crate p={[17, 3, 5]} s={10} />
        </Ferry>
        <Wave p={[16, 46, -8]} />
        <Wave p={[60, 20, -8]} n={2} />
      </g>
    ),
  },
  // The same goods, one layer for each day.
  snapshots: {
    spot: [58, 22, 124],
    draw: () => (
      <>
        <Quay />
        {[0, 1, 2, 3].map((i) => (
          <React.Fragment key={i}>
            <Box p={[-26, -26, 2 + i * 14]} s={[52, 52, 7]} tone={i === 3 ? "teal" : "plain"} />
            <On side="left" p={[-26, 26, 9 + i * 14]}>
              <Lamp x={6} y={3.5} />
              <path d="M12 3.5H30" fill="none" className="ill-soft" />
            </On>
          </React.Fragment>
        ))}
        <On side="top" p={[-26, -26, 51]} fill="none" className="ill-soft">
          <path d="M10 10H42V42H10Z" />
        </On>
      </>
    ),
  },
  // A crane brings one crate back.
  tasks: {
    spot: [54, 6, 132],
    draw: () => (
      <>
        <Quay />
        <Crate p={[-34, 2, 0]} s={16} />
        <Crate p={[-34, 20, 0]} s={16} />
        <Crate p={[-34, 11, 16]} s={16} />
        <Box p={[-30, -32, 0]} s={[18, 18, 5]} tone="deep" />
        <Box p={[-25, -27, 5]} s={[8, 8, 57]} />
        <On side="left" p={[-25, -19, 62]} className="ill-soft ill-fine" fill="none">
          <path d="M0 0L8 9L0 18L8 27L0 36L8 45L0 54" />
        </On>
        <Box p={[-40, -26, 62]} s={[72, 6, 6]} />
        <Box p={[-42, -28, 58]} s={[12, 10, 12]} tone="deep" />
        <path d={`M${at([22, -23, 62]).join()}L${at([22, -23, 42]).join()}`} fill="none" />
        <path d={`M${at([14, -31, 32]).join()}L${at([22, -23, 42]).join()}L${at([30, -15, 32]).join()}M${at([14, -15, 32]).join()}L${at([22, -23, 42]).join()}`} fill="none" />
        <Crate p={[12, -33, 12]} s={20} tone="teal" />
        <On side="top" p={[8, 14, 0]} fill="none" className="ill-soft">
          <path d="M0 0H24V24H0Z" strokeDasharray="4 3" />
        </On>
      </>
    ),
  },
  // Every crate is looked at again.
  integrity: {
    spot: [58, 26, 124],
    draw: () => {
      const [x, y] = at([10, 6, 34])
      return (
        <>
          <Quay />
          <Crate p={[-30, -30, 0]} s={26} />
          <Crate p={[4, -28, 0]} s={22} />
          <Crate p={[-28, 4, 0]} s={22} />
          <Crate p={[-26, -26, 26]} s={20} />
          <path d={`M${x + 15} ${y + 15}L${x + 31} ${y + 31}`} className="ill-pipe" stroke="var(--ill-line)" strokeWidth="9" />
          <path d={`M${x + 15} ${y + 15}L${x + 31} ${y + 31}`} className="ill-pipe" stroke="var(--ill-deep-right)" strokeWidth="6" />
          <circle cx={x} cy={y} r="22" fill="var(--ill-glass)" />
          <circle cx={x} cy={y} r="17" fill="none" className="ill-soft" />
          <path d={`M${x - 8} ${y + 0.5}l5.5 5.5l11 -12`} fill="none" stroke="var(--ill-check)" className="ill-bold" />
        </>
      )
    },
  },
  // A crate opened to see that all is there.
  tests: {
    spot: [58, 30, 124],
    draw: () => (
      <>
        <Quay />
        <OpenCrate p={[-24, -26, 0]} s={[42, 42, 24]}>
          <path d={[[-15, 7], [9, 7], [9, -17]].map(([x, y]) => `M${at([x, y, 6])}L${at([x, y, 36])}`).join("")} stroke="var(--ill-teal-top)" strokeDasharray="3 4" />
        </OpenCrate>
        <Box p={[-15, -17, 36]} s={[24, 24, 22]} tone="teal" />
        <On side="left" p={[-15, 7, 58]}>
          <path d="M7 11.500L10.500 15L17.500 7.500" fill="none" stroke="#fff" className="ill-bold" />
        </On>
        <Slab d={rounded(17, 9, 1)} p={[2, 32, 0]} h={3} tone="plain" />
      </>
    ),
  },
  // Shelves, with room left.
  storage: {
    spot: [58, 18, 124],
    draw: () => (
      <>
        <Quay />
        <Rack />
      </>
    ),
  },
  // The gate opens for who shows a pass.
  aws: {
    spot: [52, 16, 136],
    draw: () => (
      <>
        <Quay />
        <g transform="translate(-33 -7) scale(1.25)">
          <Cloud x={138} y={34} />
          <Box p={[-34, -30, 0]} s={[24, 24, 34]} />
          <Box p={[-37, -33, 34]} s={[30, 30, 5]} tone="teal" />
          <On side="left" p={[-34, -6, 34]}>
            <rect x="4" y="7" width="16" height="11" rx="1.5" fill="var(--ill-light)" />
          </On>
          <On side="right" p={[-10, -6, 34]}>
            <path d="M7 34V9H18V34" fill="var(--ill-deep-right)" />
          </On>
          <Box p={[-4, 6, 0]} s={[8, 8, 16]} tone="deep" />
          <Barrier />
        </g>
      </>
    ),
  },
  databases: {
    spot: [58, 20, 124],
    draw: () => (
      <>
        <Quay />
        {[0, 1, 2].map((i) => <Round key={i} p={[-14, -8, i * 15]} r={18} h={15} tone={i === 2 ? "teal" : "plain"} />)}
        {[0, 1].map((i) => <Round key={i} p={[24, 12, i * 10]} r={11} h={10} />)}
      </>
    ),
  },
  // Many small boxes that work as one.
  clusters: {
    spot: [58, 34, 124],
    draw: () => (
      <>
        <Quay />
        <On side="top" p={[-34, -34, 0]} fill="none" className="ill-soft">
          <path d="M0 0H68V68H0Z" strokeDasharray="4 3" />
        </On>
        {[0, 1, 2].flatMap((r) =>
          [0, 1, 2].map((c) => {
            const teal = r + c === 2
            return <Box key={`${r}${c}`} p={[-29 + c * 21, -29 + r * 21, 0]} s={[16, 16, [[26, 18, 12], [18, 24, 10], [12, 10, 16]][r][c]]} tone={teal ? "teal" : "plain"} />
          })
        )}
      </>
    ),
  },
  // The log book.
  timeline: {
    spot: [54, 42, 132],
    draw: () => (
      <>
        <Quay />
        <Lantern p={[-26, -28, 0]} />
        <Slab d={rounded(33, 24, 3)} p={[2, 6, 0]} h={3} tone="deep" />
        <Slab d="M-30 -21H-3Q0 -21 0 -19V19Q0 21 -3 21H-30Z" p={[2, 6, 3]} h={4} />
        <Slab d="M30 -21H3Q0 -21 0 -19V19Q0 21 3 21H30Z" p={[2, 6, 3]} h={4} />
        <On side="top" p={[2, 6, 7]} fill="none">
          <path className="ill-soft" d="M-20 -13H-6M-20 -5H-9M-20 3H-6M-20 11H-11M12 -13H25M12 -5H22M12 3H25" />
          {[-13, -5, 3, 11].map((y) => <circle key={y} cx="-25" cy={y} r="1.6" fill="var(--ill-deep-top)" stroke="none" />)}
          {[-13, -5, 3].map((y) => <circle key={y} cx="7" cy={y} r="1.6" fill={y === 3 ? "var(--ill-check)" : "var(--ill-deep-top)"} stroke="none" />)}
        </On>
        <On side="top" p={[2, 6, 7]}>
          <path d="M21 -21H26V14L23.500 11L21 14Z" fill="var(--ill-teal-top)" />
        </On>
      </>
    ),
  },
  // The harbour: a lighthouse, goods on the quay and the ferry.
  welcome: {
    spot: [36, 6, 168],
    draw: () => (
      <>
        <Quay a={52} b={22} y={-26} />
        <polygon points={`${at([-38, -34, 48]).join()} 232,4 236,38`} fill="var(--ill-beam)" stroke="none" />
        <Lighthouse p={[-38, -34, 0]} />
        <Crate p={[-14, -42, 0]} s={18} />
        <Crate p={[8, -40, 0]} s={16} />
        <Crate p={[-8, -36, 18]} s={13} tone="teal" />
        <Tower p={[30, -44, 0]} units={[true, true]} w={16} d={16} u={11} />
        <Bollard p={[-22, -10, 0]} />
        <Bollard p={[36, -10, 0]} />
        <Ferry p={[-32, 16, -10]}>
          <Crate p={[-4, 21, 3]} s={12} />
          <Crate p={[10, 23, 3]} s={10} tone="teal" />
        </Ferry>
        <Rope from={[-22, -10, 5]} to={[-20, 17, 5]} />
        <Rope from={[36, -10, 5]} to={[26, 20, 5]} />
        <Wave p={[-30, 56, -10]} />
        <Wave p={[34, 48, -10]} n={2} />
      </>
    ),
  },
} satisfies Record<string, Drawing>

function Rope({ from, to }: { from: V3; to: V3 }) {
  const [a, b] = [at(from), at(to)]
  return <path d={`M${a.join()}Q${(a[0] + b[0]) / 2} ${Math.max(a[1], b[1]) + 5} ${b.join()}`} fill="none" />
}

function Buoy({ p: [x, y, z], teal }: { p: V3; teal?: boolean }) {
  return (
    <>
      <Round p={[x, y, z]} r={5} h={3.500} />
      <Round p={[x, y, z + 3.5]} r={1.6} foot={3.6} h={11} tone={teal ? "teal" : "deep"} />
      <Round p={[x, y, z + 14.5]} r={2} h={2.500} />
    </>
  )
}

function Lantern({ p: [x, y, z] }: { p: V3 }) {
  return (
    <>
      <Round p={[x, y, z]} r={6} h={3} tone="deep" />
      <Round p={[x, y, z + 3]} r={4.4} h={12} tone="teal" />
      <Round p={[x, y, z + 15]} r={1.4} foot={6} h={6} tone="deep" />
    </>
  )
}

function OpenCrate({ p: [x, y, z], s: [w, d, h], children }: { p: V3; s: V3; children: React.ReactNode }) {
  const t = 3
  return (
    <>
      <polygon points={poly([x, y, z + h], [x + w, y, z + h], [x + w, y + d, z + h], [x, y + d, z + h])} fill={shade("deep", "left")} />
      <polygon points={poly([x + t, y + t, z + h], [x + w - t, y + t, z + h], [x + w - t, y + t, z], [x + t, y + t, z])} fill={shade("plain", "left")} />
      <polygon points={poly([x + t, y + t, z + h], [x + t, y + d - t, z + h], [x + t, y + d - t, z], [x + t, y + t, z])} fill={shade("plain", "right")} />
      {children}
      <polygon points={poly([x, y + d, z + h], [x + w, y + d, z + h], [x + w, y + d, z], [x, y + d, z])} fill={shade("plain", "left")} />
      <polygon points={poly([x + w, y, z + h], [x + w, y + d, z + h], [x + w, y + d, z], [x + w, y, z])} fill={shade("plain", "right")} />
      <On side="left" p={[x, y + d, z + h]} className="ill-soft" fill="none">
        <path d={`M0 ${h * 0.3}H${w}M0 ${h * 0.7}H${w}`} />
      </On>
      <On side="right" p={[x + w, y + d, z + h]} className="ill-soft" fill="none">
        <path d={`M0 ${h * 0.3}H${d}M0 ${h * 0.7}H${d}`} />
      </On>
      <path
        d={`M${poly([x, y + d, z + h], [x + w, y + d, z + h], [x + w, y, z + h], [x + w - t, y, z + h], [x + w - t, y + d - t, z + h], [x, y + d - t, z + h]).replaceAll(" ", "L")}Z`}
        fill={shade("plain", "top")}
      />
    </>
  )
}

function Rack() {
  const post = (x: number, y: number) => <Box p={[x, y, 0]} s={[4, 4, 62]} tone="deep" />
  const shelf = (z: number) => <Box p={[-32, -20, z]} s={[64, 28, 3]} />
  return (
    <>
      {post(-32, -20)}
      {post(28, -20)}
      {shelf(4)}
      <Crate p={[-25, -15, 7]} s={15} />
      <Crate p={[-6, -15, 7]} s={15} />
      <Crate p={[12, -15, 7]} s={15} tone="teal" />
      {shelf(28)}
      <Crate p={[-25, -15, 31]} s={15} tone="teal" />
      <Crate p={[-6, -15, 31]} s={15} />
      {shelf(52)}
      <Crate p={[-25, -15, 55]} s={15} />
      {post(-32, 4)}
      {post(28, 4)}
      <Crate p={[2, 20, 0]} s={15} />
    </>
  )
}

function Cloud({ x, y }: { x: number; y: number }) {
  const d = "M12 30a12 12 0 0 1 0 -24a17 17 0 0 1 32 -3a13.500 13.500 0 0 1 6 27Z"
  return (
    <g transform={`translate(${x} ${y})`}>
      <path d={d} transform="translate(-4 3)" fill="var(--ill-plain-left)" />
      <path d={d} fill="var(--ill-plain-top)" />
    </g>
  )
}

function Barrier() {
  const [x, y] = at([0, 10, 15])
  return (
    <g transform={`translate(${x} ${y}) rotate(-24)`}>
      <rect x="-9" y="-3" width="66" height="6" rx="2" fill="var(--ill-plain-top)" />
      <path d="M9 -3h9l-4 6h-9ZM27 -3h9l-4 6h-9ZM45 -3h9l-4 6h-9Z" fill="var(--ill-teal-top)" />
    </g>
  )
}

export type IllustrationName = keyof typeof drawings
export const illustrationNames = Object.keys(drawings) as IllustrationName[]

// Illustration is one of them: whole (about 160 to 280 px wide), or as a
// spot of about 72 px that shows its middle without the small lines.
export function Illustration({ name, size = "full", className }: { name: IllustrationName; size?: "full" | "spot"; className?: string }) {
  const { draw, spot } = drawings[name]
  const spotBox = `${spot[0]} ${spot[1]} ${spot[2]} ${spot[2] * 0.9}`
  return (
    <svg viewBox={size === "spot" ? spotBox : "0 0 240 180"} aria-hidden="true" focusable="false" data-size={size} className={cn("ill shrink-0", size === "spot" ? "w-20" : "w-56", className)}>
      {draw()}
    </svg>
  )
}
