// The few bun:test APIs the dashboard's tests use. The project has no
// bun-types dependency (and adds none for tests), so they are declared
// here, as dev/bun.d.ts does for the mock.

declare module "bun:test" {
  interface Matchers<R = void> {
    toBe(expected: unknown): R
    toEqual(expected: unknown): R
    toMatchObject(expected: object): R
    toBeUndefined(): R
    toBeDefined(): R
    toBeTrue(): R
    toBeFalse(): R
    toBeGreaterThan(n: number): R
    toBeLessThan(n: number): R
    toContain(item: unknown): R
    toHaveLength(n: number): R
    toMatch(pattern: string | RegExp): R
    toThrow(message?: string | RegExp): R
    not: Matchers<R>
    resolves: Matchers<Promise<void>>
    rejects: Matchers<Promise<void>>
  }
  export function expect(actual: unknown): Matchers
  export function test(name: string, fn: () => void | Promise<void>): void
  export function describe(name: string, fn: () => void): void
  export function beforeEach(fn: () => void | Promise<void>): void
  export function afterEach(fn: () => void | Promise<void>): void
}
