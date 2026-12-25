import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, setCsrf, unwrap, type Me } from './api'

export const meKey = ['me'] as const

export async function fetchMe(): Promise<Me | null> {
  const { data, response } = await api.GET('/auth/me')
  if (response.status === 401) {
    setCsrf('')
    return null
  }
  if (!response.ok || !data) throw new Error(`HTTP ${response.status}`)
  setCsrf(data.csrf_token)
  return data
}

export function useMe() {
  return useQuery({ queryKey: meKey, queryFn: fetchMe, staleTime: 60_000, retry: false })
}

export function useCan() {
  const { data } = useMe()
  return (perm: string) => !!data?.permissions?.includes(perm)
}

export function useLogout() {
  const qc = useQueryClient()
  return async () => {
    try {
      await unwrap(api.POST('/auth/logout'))
    } catch {
      /* already logged out */
    }
    setCsrf('')
    qc.setQueryData(meKey, null)
    qc.clear()
    window.location.assign('/login')
  }
}
