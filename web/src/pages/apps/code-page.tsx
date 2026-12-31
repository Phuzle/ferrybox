// Code and images (/apps/code): what ferrybox signs in with to fetch what
// the apps are made from.

import { PageHeader } from "@/components/page"
import { Beta } from "@/pages/apps/bits"
import { GitHubApp } from "@/pages/apps/github-app"
import { ImageLogins } from "@/pages/apps/image-logins"

export function CodePage() {
  return (
    <>
      <PageHeader title="Code and images" badges={<Beta />} summary="What ferrybox signs in with to fetch what your apps are made from." />
      <GitHubApp />
      <ImageLogins />
    </>
  )
}
