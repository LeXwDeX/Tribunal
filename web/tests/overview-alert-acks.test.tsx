import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { OverviewPage } from '../src/pages/OverviewPage'
import { disabledFingerprint, workspaceFingerprint } from '../src/lib/alertAcks'
import { project, review } from './fixtures'
import { createTestQueryClient, installFetch, jsonResponse, renderWithProviders } from './test-utils'

const disabled = project({ id: 42, path_with_namespace: 'group/disabled', enabled: false, created_at: '2026-01-01T00:00:00Z', revision: 3 })
const broken = project({
  id: 43,
  path_with_namespace: 'group/broken',
  created_at: '2026-01-02T00:00:00Z',
  workspace: { state: 'error', last_error: 'clone failed', last_refresh_at: '2026-02-01T00:00:00Z' },
})

// Wraps a response so a test can wait until the client has read its body, then
// yield one turn so the cache update (or its absence) has happened. This
// replaces a fixed sleep, which could pass before the late response landed.
function observeBody(response: Response): { response: Response; consumed: Promise<void> } {
  const read = response.json.bind(response)
  const consumed = new Promise<void>((done) => {
    response.json = async () => {
      const body = await read()
      done()
      return body
    }
  })
  return { response, consumed }
}

const nextTurn = () => new Promise<void>((resolve) => setTimeout(resolve, 0))

// Waits until nothing is fetching, then yields a few turns: React Query hands
// results to observers on a timer, so one turn is not always enough.
async function settle(queryClient: { isFetching: () => number }) {
  await waitFor(() => expect(queryClient.isFetching()).toBe(0))
  for (let turn = 0; turn < 3; turn += 1) await nextTurn()
}

interface Calls {
  writes: { method: string; path: string; body?: unknown }[]
}

function routeOverview(options: {
  projects?: unknown[]
  models?: unknown[]
  incomplete?: unknown[]
  acks?: () => Response | Promise<Response>
  put?: (path: string, body: { fingerprint: string }) => Response | Promise<Response>
  del?: (path: string) => Response | Promise<Response>
}): Calls {
  const calls: Calls = { writes: [] }
  installFetch((url, init) => {
    const parsed = new URL(url, 'http://localhost')
    const method = init?.method || 'GET'
    if (parsed.pathname.startsWith('/api/v1/alert-acks')) {
      if (method === 'GET') return options.acks ? options.acks() : jsonResponse({ acks: [] })
      const body = init?.body ? JSON.parse(String(init.body)) as { fingerprint: string } : undefined
      calls.writes.push({ method, path: parsed.pathname, body })
      if (method === 'PUT') {
        if (options.put) return options.put(parsed.pathname, body!)
        return jsonResponse({ key: decodeURIComponent(parsed.pathname.split('/').pop()!), fingerprint: body!.fingerprint, acked_at: '2026-11-27T10:00:00Z' })
      }
      if (options.del) return options.del(parsed.pathname)
      return new Response(null, { status: 204 })
    }
    if (parsed.pathname === '/api/v1/stats') return jsonResponse({ runs: 1 })
    if (parsed.pathname === '/api/v1/models') return jsonResponse({ models: options.models || [] })
    if (parsed.pathname === '/api/v1/projects') return jsonResponse({ projects: options.projects || [] })
    if (parsed.pathname === '/api/v1/reviews') {
      if (parsed.searchParams.get('verdict') === 'INCOMPLETE') return jsonResponse({ reviews: options.incomplete || [] })
      return jsonResponse({ reviews: [] })
    }
    return jsonResponse({})
  })
  return calls
}

function alertPanel() {
  const panel = screen.getByRole('heading', { name: '告警' }).closest('section')
  if (!panel) throw new Error('alerts panel missing')
  return panel
}

describe('overview alert acks', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('hides a row after the server stores the ack and counts only unread alerts', async () => {
    const calls = routeOverview({ projects: [disabled, broken] })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    const button = await within(panel).findByRole('button', { name: '标记已读：已停用' })
    expect(within(panel).getByText('2 项')).toBeInTheDocument()
    await userEvent.click(button)

    await waitFor(() => expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument())
    expect(calls.writes).toEqual([{ method: 'PUT', path: '/api/v1/alert-acks/disabled-42', body: { fingerprint: disabledFingerprint(disabled) } }])
    expect(within(panel).getByText('1 项')).toBeInTheDocument()
    expect(within(panel).getByText(/group\/broken 工作区异常/)).toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: '显示已读（1）' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('keeps the row and shows a toast when storing the ack fails', async () => {
    routeOverview({
      projects: [disabled],
      put: () => jsonResponse({ error: { code: 'internal', message: 'boom' } }, 500),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：已停用' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('标记已读失败')
    expect(within(panel).getByText(/group\/disabled 已停用/)).toBeInTheDocument()
    expect(within(panel).getByText('1 项')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /显示已读/ })).not.toBeInTheDocument()
  })

  it('brings an aggregate alert back with only the hits that finished after the watermark', async () => {
    const b = review({ id: 'b', status: 'completed', verdict: 'INCOMPLETE', created_at: '2026-11-27T09:00:00Z', finished_at: '2026-11-27T09:10:00Z' })
    const a = review({ id: 'a', status: 'completed', verdict: 'INCOMPLETE', created_at: '2026-11-27T08:00:00Z', finished_at: '2026-11-27T09:30:00Z' })
    routeOverview({
      incomplete: [b, a],
      acks: () => jsonResponse({ acks: [{ key: 'reviews-incomplete', fingerprint: '2026-11-27T09:10:00.000Z', acked_at: '2026-11-27T09:15:00Z' }] }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText(/自上次已读后新增 1 个已结束评审为 INCOMPLETE/)).toBeInTheDocument()
    expect(within(panel).getByText('1 项')).toBeInTheDocument()
  })

  it('offers no read button for an aggregate alert whose hits carry no usable time', async () => {
    const untimed = review({ id: 'u', status: 'completed', verdict: 'INCOMPLETE', created_at: '', finished_at: '' })
    const calls = routeOverview({ incomplete: [untimed] })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText(/1 个已结束评审为 INCOMPLETE/)).toBeInTheDocument()
    expect(within(panel).getByText('命中项缺少时间信息，无法标记已读')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: '标记已读：评审未完成' })).not.toBeInTheDocument()
    expect(calls.writes).toEqual([])
  })

  it('treats an aggregate alert as read while nothing finished after the watermark', async () => {
    const b = review({ id: 'b', status: 'completed', verdict: 'INCOMPLETE', created_at: '2026-11-27T09:00:00Z', finished_at: '2026-11-27T09:10:00Z' })
    const calls = routeOverview({
      incomplete: [b],
      acks: () => jsonResponse({ acks: [{ key: 'reviews-incomplete', fingerprint: '2026-11-27T09:10:00.000Z', acked_at: '2026-11-27T09:15:00Z' }] }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText('无未读告警')).toBeInTheDocument()
    expect(within(panel).queryByText(/INCOMPLETE（未完成）/)).not.toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: '显示已读（1）' }))
    expect(within(panel).getByText(/1 个已结束评审为 INCOMPLETE/)).toBeInTheDocument()
    expect(calls.writes).toEqual([])
  })

  it('shows read alerts on demand and undoes an ack', async () => {
    const calls = routeOverview({
      projects: [disabled, broken],
      acks: () => jsonResponse({ acks: [{ key: 'disabled-42', fingerprint: disabledFingerprint(disabled), acked_at: '2026-11-27T09:00:00Z' }] }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    const toggle = await within(panel).findByRole('button', { name: '显示已读（1）' })
    expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument()
    expect(within(panel).getByText('1 项')).toBeInTheDocument()

    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    expect(within(panel).getByText(/group\/disabled 已停用/)).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: '撤销已读：已停用' }))

    await waitFor(() => expect(calls.writes).toEqual([{ method: 'DELETE', path: '/api/v1/alert-acks/disabled-42', body: undefined }]))
    expect(await within(panel).findByRole('button', { name: '标记已读：已停用' })).toBeInTheDocument()
    expect(within(panel).getByText('2 项')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /显示已读/ })).not.toBeInTheDocument()
  })

  it('reappears when the acked object changed state', async () => {
    const stale = { ...broken, workspace: { ...broken.workspace, last_error: 'index failed' } }
    routeOverview({
      projects: [broken],
      acks: () => jsonResponse({ acks: [{ key: 'workspace-43', fingerprint: workspaceFingerprint(stale), acked_at: '2026-11-27T09:00:00Z' }] }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByRole('button', { name: '标记已读：工作区' })).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /显示已读/ })).not.toBeInTheDocument()
  })

  it('does not render alert rows until acks load', async () => {
    let release: (response: Response) => void = () => {}
    routeOverview({
      projects: [disabled],
      acks: () => new Promise<Response>((resolve) => { release = resolve }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await screen.findByText(/1 个已注册项目/)).toBeInTheDocument()
    expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument()
    release(jsonResponse({ acks: [] }))
    expect(await within(panel).findByText(/group\/disabled 已停用/)).toBeInTheDocument()
  })

  it('shows every alert without ack buttons when acks fail to load', async () => {
    routeOverview({
      projects: [disabled, broken],
      acks: () => jsonResponse({ error: { code: 'internal', message: 'boom' } }, 500),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText(/group\/disabled 已停用/)).toBeInTheDocument()
    expect(within(panel).getByText(/group\/broken 工作区异常/)).toBeInTheDocument()
    expect(within(panel).getByText('2 项')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /标记已读/ })).not.toBeInTheDocument()
    expect(within(panel).getByText(/已读记录加载失败/)).toHaveAttribute('role', 'status')
  })
  it('ignores cached acks after a failed refetch and shows every alert', async () => {
    routeOverview({
      projects: [disabled, broken],
      acks: () => jsonResponse({ error: { code: 'internal', message: 'boom' } }, 500),
    })
    const queryClient = createTestQueryClient()
    queryClient.setQueryData(['alert-acks'], { acks: [{ key: 'disabled-42', fingerprint: disabledFingerprint(disabled), acked_at: '2026-11-27T09:00:00Z' }] })
    renderWithProviders(<OverviewPage />, { route: '/', queryClient })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText(/已读记录加载失败/)).toHaveAttribute('role', 'status')
    expect(within(panel).getByText(/group\/disabled 已停用/)).toBeInTheDocument()
    expect(within(panel).getByText(/group\/broken 工作区异常/)).toBeInTheDocument()
    expect(within(panel).getByText('2 项')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /标记已读|撤销已读|显示已读/ })).not.toBeInTheDocument()
  })

  it('collapses "show read" after consecutive undos so a new ack hides its row', async () => {
    const releases: (() => void)[] = []
    routeOverview({
      projects: [disabled, broken],
      acks: () => jsonResponse({ acks: [
        { key: 'disabled-42', fingerprint: disabledFingerprint(disabled), acked_at: '2026-11-27T09:00:00Z' },
        { key: 'workspace-43', fingerprint: workspaceFingerprint(broken), acked_at: '2026-11-27T09:00:00Z' },
      ] }),
      del: () => new Promise<Response>((resolve) => { releases.push(() => resolve(new Response(null, { status: 204 }))) }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '显示已读（2）' }))
    // Both undos start before either response arrives.
    await userEvent.click(within(panel).getByRole('button', { name: '撤销已读：已停用' }))
    await userEvent.click(within(panel).getByRole('button', { name: '撤销已读：工作区' }))
    await waitFor(() => expect(releases).toHaveLength(2))
    releases.forEach((release) => release())
    await within(panel).findByRole('button', { name: '标记已读：工作区' })
    await waitFor(() => expect(within(panel).queryByRole('button', { name: /显示已读/ })).not.toBeInTheDocument())

    await userEvent.click(within(panel).getByRole('button', { name: '标记已读：已停用' }))
    await waitFor(() => expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument())
    expect(within(panel).getByRole('button', { name: '显示已读（1）' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('moves focus to the next ack button, then the previous one, then the toggle', async () => {
    const third = project({ id: 44, path_with_namespace: 'group/third', enabled: false, created_at: '2026-01-03T00:00:00Z', revision: 1 })
    routeOverview({ projects: [disabled, broken, third] })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    // Rows: disabled-42, workspace-43, disabled-44. Acking the middle row
    // moves focus to the next one.
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：工作区' }))
    await waitFor(() => expect(within(panel).queryByText(/group\/broken 工作区异常/)).not.toBeInTheDocument())
    const remaining = within(panel).getAllByRole('button', { name: '标记已读：已停用' })
    expect(remaining).toHaveLength(2)
    expect(remaining[1]).toHaveFocus()
    // The last row has no next row, so focus moves to the previous one.
    await userEvent.click(remaining[1])
    await waitFor(() => expect(within(panel).queryByText(/group\/third 已停用/)).not.toBeInTheDocument())
    const last = within(panel).getByRole('button', { name: '标记已读：已停用' })
    expect(last).toHaveFocus()
    // No row remains, so focus moves to the "show read" toggle.
    await userEvent.click(last)
    await within(panel).findByText('无未读告警')
    expect(within(panel).getByRole('button', { name: '显示已读（3）' })).toHaveFocus()
  })

  it('ignores a stale acks read that finishes after the write', async () => {
    const stale: ((response: Response) => void)[] = []
    let reads = 0
    routeOverview({
      projects: [disabled],
      acks: () => {
        reads += 1
        if (reads === 1) return jsonResponse({ acks: [] })
        return new Promise<Response>((resolve) => { stale.push(resolve) })
      },
    })
    const { queryClient } = renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    const button = await within(panel).findByRole('button', { name: '标记已读：已停用' })
    // A refetch started before the click is still in flight when the write lands.
    void queryClient.refetchQueries({ queryKey: ['alert-acks'] })
    await waitFor(() => expect(stale).toHaveLength(1))
    await userEvent.click(button)
    await waitFor(() => expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument())

    const late = observeBody(jsonResponse({ acks: [] }))
    stale[0](late.response)
    await late.consumed
    await settle(queryClient)
    expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: '显示已读（1）' })).toBeInTheDocument()
  })

  it('ignores an acks read that starts while the write is in flight', async () => {
    const stale: ((response: Response) => void)[] = []
    const releases: (() => void)[] = []
    let reads = 0
    routeOverview({
      projects: [disabled],
      acks: () => {
        reads += 1
        if (reads === 1) return jsonResponse({ acks: [] })
        return new Promise<Response>((resolve) => { stale.push(resolve) })
      },
      put: (path, body) => new Promise<Response>((resolve) => {
        releases.push(() => resolve(jsonResponse({ key: decodeURIComponent(path.split('/').pop()!), fingerprint: body.fingerprint, acked_at: '2026-11-27T10:00:00Z' })))
      }),
    })
    const { queryClient } = renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：已停用' }))
    await waitFor(() => expect(releases).toHaveLength(1))
    // Window focus or a reconnect starts a read after the write began; the
    // server answers it with the list from before the write.
    void queryClient.refetchQueries({ queryKey: ['alert-acks'] })
    await waitFor(() => expect(stale).toHaveLength(1))
    releases[0]()
    await waitFor(() => expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument())

    const late = observeBody(jsonResponse({ acks: [] }))
    stale[0](late.response)
    await late.consumed
    await settle(queryClient)
    expect(within(panel).queryByText(/group\/disabled 已停用/)).not.toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: '显示已读（1）' })).toBeInTheDocument()
  })

  it('keeps the load-failure notice when a write finishes after the acks read failed', async () => {
    const releases: (() => void)[] = []
    let writeRead = false
    let reads = 0
    routeOverview({
      projects: [disabled],
      acks: () => {
        reads += 1
        return reads === 1 ? jsonResponse({ acks: [] }) : jsonResponse({ error: { code: 'internal', message: 'boom' } }, 500)
      },
      put: (path, body) => new Promise<Response>((resolve) => {
        releases.push(() => {
          const written = observeBody(jsonResponse({ key: decodeURIComponent(path.split('/').pop()!), fingerprint: body.fingerprint, acked_at: '2026-11-27T10:00:00Z' }))
          written.consumed.then(() => { writeRead = true })
          resolve(written.response)
        })
      }),
    })
    const { queryClient } = renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：已停用' }))
    await waitFor(() => expect(releases).toHaveLength(1))
    // The refetch fails while the write is still in flight.
    void queryClient.refetchQueries({ queryKey: ['alert-acks'] })
    expect(await within(panel).findByText('已读记录加载失败，暂时显示全部告警，不能标记已读。')).toBeInTheDocument()
    releases[0]()
    await waitFor(() => expect(writeRead).toBe(true))
    await settle(queryClient)

    expect(within(panel).getByText('已读记录加载失败，暂时显示全部告警，不能标记已读。')).toBeInTheDocument()
    expect(within(panel).getByText(/group\/disabled 已停用/)).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /已读：/ })).not.toBeInTheDocument()
  })

  it('encodes a provider id that is not a valid key so the alert can still be acked', async () => {
    const calls = routeOverview({ models: [{ id: 'org/model v1', display_name: 'Odd', stats_24h: { errors: 2 } }] })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：Provider' }))

    await waitFor(() => expect(calls.writes).toHaveLength(1))
    expect(decodeURIComponent(calls.writes[0].path)).toBe('/api/v1/alert-acks/provider-x:6f72672f6d6f64656c207631')
    await waitFor(() => expect(within(panel).queryByText(/Odd 近 24 小时/)).not.toBeInTheDocument())
  })

  it('explains why an alert whose key is too long cannot be marked read', async () => {
    const calls = routeOverview({ models: [{ id: 'm'.repeat(200), display_name: 'Long', stats_24h: { errors: 2 } }] })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    expect(await within(panel).findByText(/Long 近 24 小时有 2 次错误/)).toBeInTheDocument()
    expect(within(panel).getByText('标识过长，无法标记已读')).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /已读：/ })).not.toBeInTheDocument()
    expect(calls.writes).toEqual([])
  })

  it('does not steal focus when the user moved it away while the write was in flight', async () => {
    const releases: (() => void)[] = []
    routeOverview({
      projects: [disabled],
      put: (path, body) => new Promise<Response>((resolve) => {
        releases.push(() => resolve(jsonResponse({ key: decodeURIComponent(path.split('/').pop()!), fingerprint: body.fingerprint, acked_at: '2026-11-27T10:00:00Z' })))
      }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：已停用' }))
    await waitFor(() => expect(releases).toHaveLength(1))
    // The user clicks on empty page space; focus falls to body.
    await userEvent.click(document.body)
    expect(document.body).toHaveFocus()
    releases[0]()
    await within(panel).findByText('无未读告警')

    expect(document.body).toHaveFocus()
    expect(within(panel).getByRole('button', { name: '显示已读（1）' })).not.toHaveFocus()
  })

  it('shows a busy state on the focused button and ignores a second click while the write is in flight', async () => {
    const releases: (() => void)[] = []
    const calls = routeOverview({
      projects: [disabled],
      put: (path, body) => new Promise<Response>((resolve) => {
        releases.push(() => resolve(jsonResponse({ key: decodeURIComponent(path.split('/').pop()!), fingerprint: body.fingerprint, acked_at: '2026-11-27T10:00:00Z' })))
      }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    const button = await within(panel).findByRole('button', { name: '标记已读：已停用' })
    await userEvent.click(button)
    await waitFor(() => expect(releases).toHaveLength(1))

    expect(button).toHaveTextContent('保存中…')
    // The accessible name follows the busy state, or a screen reader would
    // keep announcing the idle label while the button ignores clicks.
    expect(within(panel).getByRole('button', { name: '正在保存：已停用' })).toBe(button)
    expect(button).toHaveAttribute('aria-busy', 'true')
    expect(button).toHaveAttribute('aria-disabled', 'true')
    expect(button).not.toBeDisabled()
    expect(button).toHaveFocus()
    await userEvent.click(button)
    expect(calls.writes).toHaveLength(1)
    releases[0]()
    await within(panel).findByText('无未读告警')
  })

  it('keeps the focus hand-off of a write that settles together with another one', async () => {
    const releases = new Map<string, () => void>()
    routeOverview({
      projects: [disabled, broken],
      put: (path, body) => new Promise<Response>((resolve) => {
        releases.set(decodeURIComponent(path.split('/').pop()!), () => resolve(jsonResponse({ key: decodeURIComponent(path.split('/').pop()!), fingerprint: body.fingerprint, acked_at: '2026-11-27T10:00:00Z' })))
      }),
    })
    renderWithProviders(<OverviewPage />, { route: '/' })
    await screen.findByRole('heading', { name: '告警' })
    const panel = alertPanel()
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：已停用' }))
    await userEvent.click(await within(panel).findByRole('button', { name: '标记已读：工作区' }))
    await waitFor(() => expect(releases.size).toBe(2))
    // The second (focused) write settles first, then the first one right after.
    releases.get('workspace-43')!()
    releases.get('disabled-42')!()
    await within(panel).findByText('无未读告警')

    expect(within(panel).getByRole('button', { name: '显示已读（2）' })).toHaveFocus()
  })
})
