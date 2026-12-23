import { buttonVariants } from "@/components/ui/button"

import { Nothing } from "./bits"
import { useParts } from "./parts"
import { ProposedLinks } from "./proposed/links"

export function SettingsPage() {
  const { Page } = useParts()
  return (
    <Page title="Settings">
      <Nothing
        title="This screen is not drawn in the mockup"
        action={
          <a href="/settings/notifications?fixture=mockup-busy" className={buttonVariants({ variant: "outline" })}>
            Open today's settings
          </a>
        }
      >
        It keeps what it has today (notifications, updates, the terminal), as one page without tabs, in the parts of the direction you pick.
      </Nothing>
      <ProposedLinks area="settings" />
    </Page>
  )
}
