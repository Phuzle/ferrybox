import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import type { Page } from "@/lib/nav"

export function PlaceholderPage({ page }: { page: Page }) {
  const Icon = page.icon
  return (
    <Empty className="flex-1 border border-dashed">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <Icon />
        </EmptyMedia>
        <EmptyTitle>{page.title} is not on the dashboard yet</EmptyTitle>
        <EmptyDescription>
          {page.cli ? "Until it is, the command line does the same job." : "This part of ferrybox is still being built."}
        </EmptyDescription>
      </EmptyHeader>
      {page.cli && (
        <EmptyContent>
          <code className="rounded-md bg-muted px-2 py-1 font-mono text-sm">{page.cli}</code>
        </EmptyContent>
      )}
    </Empty>
  )
}
