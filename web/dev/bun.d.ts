// The few Bun APIs mock.ts uses. The project has no bun-types dependency
// (and adds none for a dev tool), so they are declared here.

interface BunServer {
  readonly port: number
  readonly hostname: string
  stop(closeActiveConnections?: boolean): void
}

interface BunServeOptions {
  hostname?: string
  port?: number
  idleTimeout?: number
  fetch(req: Request, server: BunServer): Response | Promise<Response>
}

declare const Bun: {
  serve(options: BunServeOptions): BunServer
  env: Record<string, string | undefined>
}
