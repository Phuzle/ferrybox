import * as React from "react"
import { RefreshCwIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { Button } from "@/components/ui/button"
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage, runAction } from "@/lib/actions"
import { api } from "@/lib/api"

export function LoginPage({
  passwordSet,
  onSignedIn,
  onRecheck,
}: {
  passwordSet: boolean
  onSignedIn: () => void
  onRecheck: () => void
}) {
  const [password, setPassword] = React.useState("")
  const [error, setError] = React.useState<string>()
  const [pending, setPending] = React.useState(false)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setPending(true)
    setError(undefined)
    // quiet: the form says what went wrong, under the field.
    const r = await runAction(() => api.login(password), {
      success: "Signed in",
      error: "Could not sign in",
      quiet: true,
    })
    setPending(false)
    if (r.ok) {
      onSignedIn()
    } else {
      setError(errorMessage(r.error))
      setPassword("")
    }
  }

  return (
    <div className="flex min-h-svh items-center justify-center bg-background p-6">
      <main className="flex w-full max-w-xs flex-col gap-8">
        <div className="flex flex-col items-center gap-3">
          <BrandMark className="size-12" />
          <h1 className="page-title">Sign in to ferrybox</h1>
        </div>
          {passwordSet ? (
            <form onSubmit={submit}>
              <FieldGroup>
                <Field data-invalid={error ? true : undefined}>
                  <FieldLabel htmlFor="password">Dashboard password</FieldLabel>
                  <Input
                    id="password"
                    type="password"
                    autoComplete="current-password"
                    autoFocus
                    required
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    aria-invalid={error ? true : undefined}
                  />
                  {error && <FieldError>{error}</FieldError>}
                </Field>
                <Button type="submit" disabled={pending || password === ""}>
                  {pending && <Spinner data-icon="inline-start" />}
                  Sign in
                </Button>
              </FieldGroup>
            </form>
          ) : (
            <div className="flex flex-col gap-4">
              <p className="text-center text-muted-foreground">
                <span className="block font-medium text-foreground">No password yet</span>
                Set one in a terminal with <code className="font-mono text-foreground">ferrybox password</code>, then check again.
              </p>
              <Button variant="outline" onClick={onRecheck}>
                <RefreshCwIcon data-icon="inline-start" />
                Check again
              </Button>
            </div>
          )}
      </main>
    </div>
  )
}
