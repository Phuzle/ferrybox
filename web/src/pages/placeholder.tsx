import { Cli, Nothing, PageHeader } from "@/components/page"
import type { Page } from "@/lib/nav"

export function PlaceholderPage({ page }: { page: Page }) {
  return (
    <>
      <PageHeader title={page.title} />
      <Nothing>
        Not on the dashboard yet.{" "}
        {page.cli && (
          <>
            Use <Cli args={page.cli} /> until it is.
          </>
        )}
      </Nothing>
    </>
  )
}
