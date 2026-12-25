// The Docker mockup's pages by their address.

import type * as React from "react"

import { NavTabs } from "@/components/nav-tabs"
import { PageHeader } from "@/components/page"
import { AgentsPage } from "@/docker/agents"
import { AlertsPage } from "@/docker/alerts"
import { DemoStates } from "@/docker/bits"
import { CleanupPage } from "@/docker/cleanup"
import { ColimaPage } from "@/docker/colima"
import { ContainerPage } from "@/docker/container"
import { ContainersPage } from "@/docker/containers"
import { IncidentPage } from "@/docker/incident"
import { MenuBarPage } from "@/docker/menu-bar"
import { OverviewPage } from "@/docker/overview"
import { RepairDialog } from "@/docker/repair"
import { RulePage } from "@/docker/rule"
import { RulesPage } from "@/docker/rules"
import { DockerSettingsPage } from "@/docker/settings"
import { settingsTabs } from "@/lib/nav"

const pages: Record<string, () => React.ReactNode> = {
  "/docker/overview": OverviewPage,
  "/docker/containers": ContainersPage,
  "/docker/alerts": AlertsPage,
  "/docker/rules": RulesPage,
  "/docker/cleanup": CleanupPage,
  "/docker/colima": ColimaPage,
  "/docker/menu-bar": MenuBarPage,
}

export function DockerMockup({ path, detail, params }: { path: string; detail?: string; params: Record<string, string> }) {
  const Page = pages[path]
  const inSettings = path.startsWith("/settings/")
  return (
    <>
      {inSettings && (
        <>
          <PageHeader title="Settings" />
          <NavTabs tabs={settingsTabs.map((t) => ({ label: t.title, href: t.path, icon: t.icon }))} path={path} label="Settings" />
        </>
      )}
      {path === "/settings/docker" ? (
        <DockerSettingsPage />
      ) : path === "/settings/agents" ? (
        <AgentsPage />
      ) : detail === "/docker/containers/:name" ? (
        <ContainerPage key={params.name} name={params.name} />
      ) : detail === "/docker/alerts/:id" ? (
        <IncidentPage key={params.id} id={params.id} />
      ) : detail === "/docker/rules/:id" ? (
        <RulePage key={params.id} id={params.id} />
      ) : Page ? (
        <Page />
      ) : (
        <PageHeader title="Nothing here" />
      )}
      <RepairDialog />
      <DemoStates />
    </>
  )
}
