import { PageHeader } from "@/components/page"

export function DockerAlertPage({ id }: { id: string }) {
  return <PageHeader title={`Alert ${id}`} />
}
