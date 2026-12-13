export interface Work {
  id: string
  title: string
  session: string
  revision: number
  through: number
  ready: boolean
  chapters: { ordinal: number; title: string; start: number; end: number; uncertain: boolean }[]
}
export interface Segments {
  before: string
  highlight: string
  after: string
}
export interface Match {
  index: number
  paragraph: string
  range?: { Start: number; End: number }
}

export type PublishFetch = (input: string, init?: RequestInit) => Promise<Response>

async function request<T>(
  url: string,
  options: RequestInit,
  fetchFn?: PublishFetch,
): Promise<T> {
  const doFetch: PublishFetch = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, { ...options, cache: 'no-store' })
  if (!response.headers.get('content-type')?.includes('application/json')) {
    throw new Error('Start the Sagabreaker service to open your own book.')
  }
  const data = await response.json()
  if (!response.ok) throw new Error(data.error?.message ?? 'The library is unavailable.')
  return data
}

export type ImportSource = { file: File } | { text: string; title: string } | { id: string }
export function openWork(source: ImportSource, through: number, signal: AbortSignal) {
  let path = '/works'
  let body: BodyInit | undefined
  if ('id' in source) {
    path += '/' + encodeURIComponent(source.id.trim()) + '/open'
  } else {
    const picked =
      'file' in source
        ? source.file
        : new File([source.text], (source.title.trim() || 'Untitled') + '.txt', { type: 'text/plain' })
    if (!picked.size) throw new Error('Choose a file with some text.')
    if (picked.size > 5 * 1024 * 1024) throw new Error('Choose a file of 5 MiB or less.')
    const lowerName = picked.name.toLowerCase()
    const isEPUB = lowerName.endsWith('.epub')
    if (!isEPUB && !lowerName.endsWith('.txt')) throw new Error('Choose a UTF-8 .txt or .epub file.')
    // Browsers label .epub files inconsistently; the API expects an
    // epub (or octet-stream) multipart part, so normalize the type.
    const file = isEPUB
      ? new File([picked], picked.name, { type: 'application/epub+zip' })
      : picked
    body = new FormData()
    body.set('file', file)
  }
  return request<Work>(path + '?through=' + through, { method: 'POST', body, signal })
}

function session(work: Work) {
  return '/works/' + work.id + '/sessions/' + work.session
}

export function readChapter(work: Work, index: number, signal: AbortSignal, range?: Match['range']) {
  const url = session(work) + '/source?revision=' + work.revision + '&chapter=' + (index + 1)
  return request<Segments>(url + (range ? '&start=' + range.Start + '&end=' + range.End : ''), {
    signal,
  })
}

export interface PublishReceipt {
  public: boolean
  already: boolean
  work_id: string
}

/**
 * Publish one of the signed-in operator's own uploads (T9.2).
 * Every refusal is the server's shared generic 404, surfaced here
 * as that same message — the client never learns whether the caller
 * was a non-operator, the work was foreign, or it did not exist.
 */
export async function publishWork(workId: string, fetchFn?: PublishFetch): Promise<PublishReceipt> {
  const receipt = await request<PublishReceipt>(
    '/works/' + encodeURIComponent(workId) + '/publish',
    { method: 'POST', headers: { Accept: 'application/json' } },
    fetchFn,
  )
  if (!receipt || receipt.public !== true || typeof receipt.already !== 'boolean') {
    throw new Error('Publish unavailable.')
  }
  return receipt
}

export async function find(work: Work, quote: string, signal: AbortSignal): Promise<Match | undefined> {
  const result = await request<{
    status: string
    passage?: Segments & { chapter: number; original: Match['range'] }
  }>(session(work) + '/find?revision=' + work.revision, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ quote }),
    signal,
  })
  if (result.status === 'ambiguous') throw new Error('More than one match. Try a longer phrase.')
  const p = result.passage
  if (p) return { index: p.chapter - 1, paragraph: p.before + p.highlight + p.after, range: p.original }
}
