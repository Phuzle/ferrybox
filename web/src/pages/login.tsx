import * as React from "react"
import { RefreshCwIcon, TriangleAlertIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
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
      <Card className="w-full max-w-sm">
        <CardHeader className="items-center text-center">
          <BrandMark className="mx-auto size-12" />
          <CardTitle className="text-xl">Sign in to ferrybox</CardTitle>
          <CardDescription>The dashboard for keys, SSH and backups on this machine.</CardDescription>
        </CardHeader>
        <CardContent>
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
              <Alert>
                <TriangleAlertIcon />
                <AlertTitle>No dashboard password yet</AlertTitle>
                <AlertDescription>
                  <p>
                    Set one in a terminal with <code className="font-mono">ferrybox password</code>, then check again.
                  </p>
                </AlertDescription>
              </Alert>
              <Button variant="outline" onClick={onRecheck}>
                <RefreshCwIcon data-icon="inline-start" />
                Check again
              </Button>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
