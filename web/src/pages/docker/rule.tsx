import { PageHeader } from "@/components/page"

export function DockerRulePage({ id }: { id: string }) {
  return <PageHeader title={`Rule ${id}`} />
}
