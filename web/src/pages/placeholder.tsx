import { Nothing, PageHeader } from "@/components/page"
import type { Page } from "@/lib/nav"

export function PlaceholderPage({ page }: { page: Page }) {
  return (
    <>
      <PageHeader title={page.title} />
      <Nothing>
        Not on the dashboard yet.{" "}
        {page.cli && (
          <>
            Use <code className="font-mono text-foreground">{page.cli}</code> until it is.
          </>
        )}
      </Nothing>
    </>
  )
}
