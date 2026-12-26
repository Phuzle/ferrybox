// Docker's rules as the daemon has them (internal/docker/rules.go).

// dockerRuleTitle is what the breadcrumb and the tab say.
export const dockerRuleTitle = (id: string): string => (id === "repair" ? "Automatic repair" : `Rule ${id}`)
