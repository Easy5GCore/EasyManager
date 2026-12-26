import createClient, { type Middleware } from 'openapi-fetch'
import type { components, paths } from '@/api/schema'

export type Schemas = components['schemas']
export type Me = Schemas['MeBody']
export type Job = Schemas['Job']
export type JobEvent = Schemas['Event']
export type JobStats = Schemas['Stats']
export type AuditRecord = Schemas['Record']
export type User = Schemas['User']
export type Role = Schemas['Role']
export type FleetView = Schemas['FleetView']
export type FleetPair = Schemas['FleetPair']
export type FleetNode = Schemas['FleetNode']
export type FleetCertificate = Schemas['FleetCertificate']
export type AdoptResult = Schemas['AdoptResult']
export type FleetOwnership = Schemas['FleetOwnership']
export type OwnResult = Schemas['OwnResult']
export type OpenResult = Schemas['OpenResult']

let csrfToken = ''
export function setCsrf(token: string | undefined) {
  csrfToken = token ?? ''
}

/** ApiError carries the server's problem detail. */
export class ApiError extends Error {
  status: number
  detail: string
  /** The problem's code (ProblemDetails.code, e.g. cluster.adopted); "" when none. */
  code: string
  constructor(status: number, detail: string, code = '') {
    super(detail)
    this.status = status
    this.detail = detail
    this.code = code
  }
}

/** appHeaders adds what the app sends with a session request: the CSRF token on writes. */
export function appHeaders(method: string, headers: Headers) {
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method.toUpperCase()) && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
}

const csrf: Middleware = {
  onRequest({ request }) {
    appHeaders(request.method, request.headers)
    return request
  },
}

export const api = createClient<paths>({ baseUrl: '/api/v1', credentials: 'same-origin' })
api.use(csrf)

type Result<T> = { data?: T; error?: unknown; response: Response }

/** unwrap returns data or throws an ApiError with the server's message. */
export async function unwrap<T>(p: Promise<Result<T>>): Promise<T> {
  const { data, error, response } = await p
  if (!response.ok) {
    const e = error as { detail?: string; title?: string; code?: string; errors?: { message?: string; location?: string }[] } | undefined
    let msg = e?.detail || e?.title || response.statusText || `HTTP ${response.status}`
    if (e?.errors?.length) {
      msg += ': ' + e.errors.map((x) => [x.location, x.message].filter(Boolean).join(' ')).join('; ')
    }
    if (response.status === 401 && !location.pathname.startsWith('/login') && !location.pathname.startsWith('/setup')) {
      window.dispatchEvent(new CustomEvent('easymanager:unauthorized'))
    }
    throw new ApiError(response.status, msg, e?.code ?? '')
  }
  return data as T
}

export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) return e.detail
  if (e instanceof Error) return e.message
  return String(e)
}
