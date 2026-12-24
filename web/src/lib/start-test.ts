import { runAction } from "@/lib/actions"
import { testData, testPath, testsApi } from "@/lib/restore-tests"
import { navigate } from "@/lib/router"

// startTest starts a test restore (no tag: of the newest backup) and opens
// its page.
export async function startTest(tenant: string, job: string, tag?: string) {
  const r = await runAction(() => testsApi.start(tenant, job, tag), { error: "Could not start the test", invalidate: testData })
  if (r.ok) navigate(testPath(r.value.test.id))
}
