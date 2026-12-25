// The dashboard only opens on the computer that ferrybox runs on, so the
// browser's own system is that computer's.
export const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

// thisComputer is what the dashboard calls it in a sentence.
export const thisComputer = isMac ? "this Mac" : "this computer"
