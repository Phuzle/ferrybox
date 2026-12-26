// Docker's alerts as the daemon has them (internal/docker/alerts.go).

// dockerAlertTitle is what the breadcrumb and the tab say.
export const dockerAlertTitle = (id: string): string => `Alert ${id}`
