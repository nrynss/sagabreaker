import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Explorer from './Explorer.svelte'
import { createExplorerStore, scopeKeyFor } from './store.svelte'
import {
  fixtureAnswerMentions,
  fixtureAnswerText,
  fixtureCitations,
  fixtureExplorerData,
} from './fixtures'
import { storylineMatchForTarget } from '../storyline/api'
import { books } from '../../fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function wholeProps(store = createExplorerStore('whole')) {
  return {
    explorer: store,
    data: fixtureExplorerData('whole'),
    scopeKey: 'whole',
    chapter: 0,
    answerText: fixtureAnswerText,
    mentions: fixtureAnswerMentions,
    citations: fixtureCitations,
    suggestions: ['Ask about the token?'],
  }
}

it('store: setScope clears every stale field once, same scope is a no-op', () => {
  const store = createExplorerStore('whole')
  store.selectCharacter('wren', 'Lúcia Vale')
  store.selectBeat('beat-token', { threadId: 'thread-token', threadTitle: 'The brass token' })
  store.setChapter(4)
  store.setSlider({ index: 3, sceneId: 'scene-3', chapter: 2 })
  store.setSuggestions(['Ask about Lúcia Vale?'])
  store.highlightPassage({ chapter: 1, beatId: 'beat-token', quote: 'q' })
  const generation = store.scopeGeneration

  expect(store.setScope('whole')).toBe(false)
  expect(store.scopeGeneration).toBe(generation)
  expect(store.selectedCharacterId).toBe('wren')

  expect(store.setScope('restricted')).toBe(true)
  expect(store.scopeKey).toBe('restricted')
  expect(store.scopeGeneration).toBe(generation + 1)
  expect(store.selectedCharacterId).toBeNull()
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBeNull()
  expect(store.chapter).toBeNull()
  expect(store.slider).toBeNull()
  expect(store.highlightedPassage).toBeNull()
  expect(store.suggestions).toEqual([])
  expect(store.threadTitle).toBeNull()
  expect(store.selectionLabel).toBeNull()
  expect(store.announcement).toContain('Scope changed')
  expect(scopeKeyFor(['w', 's', 3, 0])).toBe('w:s:3:0')
})

it('store: first scope priming from empty is silent, later changes announce', () => {
  const store = createExplorerStore()
  expect(store.setScope('whole')).toBe(true)
  expect(store.announcement).toBe('')
  // A later change with nothing selected is still silent (T9.5):
  // there was no selection for the reader to lose.
  expect(store.setScope('restricted')).toBe(true)
  expect(store.announcement).toBe('')
  // A genuine mid-session change with a selection announces.
  store.selectCharacter('mina', 'Mina')
  expect(store.setScope('whole')).toBe(true)
  expect(store.announcement).toContain('Scope changed')
  expect(store.selectedCharacterId).toBeNull()
})

it('store: open-time scope switches are silent (fresh, over demo, work change)', () => {
  // Open fresh: empty → remote primes silently.
  const fresh = createExplorerStore()
  expect(fresh.setScope('remote:w-scarlet:s1:1:0')).toBe(true)
  expect(fresh.announcement).toBe('')

  // Open over the bundled demo: the landing→open path mounts a
  // transient fixture scope first, then switches to the remote
  // work — silent with nothing selected, and silent even with a
  // demo selection because the work changed (T9.5).
  const overDemo = createExplorerStore()
  overDemo.setScope('fixture:0:ready')
  expect(overDemo.setScope('remote:w-scarlet:s1:1:0')).toBe(true)
  expect(overDemo.announcement).toBe('')
  overDemo.setScope('fixture:0:ready')
  overDemo.selectCharacter('mina', 'Mina')
  expect(overDemo.setScope('remote:w-scarlet:s1:1:0')).toBe(true)
  expect(overDemo.announcement).toBe('')
  expect(overDemo.selectedCharacterId).toBeNull()

  // Same work, revision/through change, with a selection:
  // announces and clears (the genuine mid-session case).
  const sameWork = createExplorerStore('remote:w-scarlet:s1:1:0')
  sameWork.selectCharacter('holmes', 'Holmes')
  expect(sameWork.setScope('remote:w-scarlet:s1:2:2')).toBe(true)
  expect(sameWork.announcement).toContain('Scope changed')
  expect(sameWork.selectedCharacterId).toBeNull()
  // Same work again but nothing selected: silent.
  expect(sameWork.setScope('remote:w-scarlet:s1:3:0')).toBe(true)
  expect(sameWork.announcement).toBe('')
})

it('store: selectCharacter and highlightPassage reconcile beat/thread in one place', () => {
  const store = createExplorerStore('whole')
  store.registerBeats([
    { id: 'beat-token', character_ids: ['mina', 'wren'], threadId: 'thread-token', threadTitle: 'The brass token' },
    { id: 'beat-ledger', character_ids: ['mina', 'sana'], threadId: 'thread-ledger', threadTitle: 'The ledger' },
  ])
  store.selectBeat('beat-token', { threadId: 'thread-token', threadTitle: 'The brass token' })
  // Wren is in beat-token: selection survives.
  store.selectCharacter('wren', 'Wren')
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.threadTitle).toBe('The brass token')
  // Sana is not: beat and thread clear together.
  store.selectCharacter('sana', 'Sana')
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBeNull()
  expect(store.threadTitle).toBeNull()

  // highlightPassage replaces beat/thread from the registry...
  store.highlightPassage({ chapter: 2, beatId: 'beat-ledger' })
  expect(store.selectedBeatId).toBe('beat-ledger')
  expect(store.selectedThreadId).toBe('thread-ledger')
  expect(store.threadTitle).toBe('The ledger')
  // ...and clears them when the target carries no beat.
  store.highlightPassage({ chapter: 1, quote: 'A woman in a green coat set down a brass token.' })
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBeNull()
  expect(store.threadTitle).toBeNull()
})

it('store: setScope clears the beat registry; selectThread reconciles the beat', () => {
  const store = createExplorerStore('whole')
  const beats = [
    { id: 'beat-token', character_ids: ['mina', 'wren'], threadId: 'thread-token', threadTitle: 'The brass token' },
    { id: 'beat-ledger', character_ids: ['mina', 'sana'], threadId: 'thread-ledger', threadTitle: 'The ledger' },
  ]
  store.registerBeats(beats)
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.threadTitle).toBe('The brass token')

  // Same-thread explicit selection preserves the beat...
  store.selectThread('thread-token', 'The brass token')
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.threadTitle).toBe('The brass token')
  // ...a different thread wins and clears it.
  store.selectThread('thread-ledger', 'The ledger')
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBe('thread-ledger')
  expect(store.threadTitle).toBe('The ledger')

  // Old-scope beatId-only highlight after a scope switch must not
  // be accepted: the registry was cleared with the scope.
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.selectedBeatId).toBe('beat-token')
  store.setScope('restricted')
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBeNull()
  expect(store.threadTitle).toBeNull()

  // A valid in-scope beat applies once Explorer re-registers.
  store.registerBeats(beats)
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.threadTitle).toBe('The brass token')
})

it('store: selectThread(null) clears beat and thread but keeps character', () => {
  const store = createExplorerStore('whole')
  store.registerBeats([
    { id: 'beat-token', character_ids: ['mina', 'wren'], threadId: 'thread-token', threadTitle: 'The brass token' },
  ])
  store.selectCharacter('mina', 'Mina')
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.effectiveThreadId).toBe('thread-token')

  store.selectThread(null)
  expect(store.selectedBeatId).toBeNull()
  expect(store.selectedThreadId).toBeNull()
  expect(store.effectiveThreadId).toBeNull()
  expect(store.selectedCharacterId).toBe('mina')
  expect(store.announcement).toBe('Selection cleared.')
})

it('store: registerBeats remap updates effectiveThreadId without reselection', () => {
  const store = createExplorerStore('whole')
  store.registerBeats([
    { id: 'beat-token', character_ids: ['mina'], threadId: 'thread-a', threadTitle: 'Thread A' },
  ])
  store.highlightPassage({ chapter: 1, beatId: 'beat-token' })
  expect(store.effectiveThreadId).toBe('thread-a')

  store.registerBeats([
    { id: 'beat-token', character_ids: ['mina'], threadId: 'thread-b', threadTitle: 'Thread B' },
  ])
  expect(store.selectedBeatId).toBe('beat-token')
  expect(store.beatThreadId).toBe('thread-b')
  expect(store.effectiveThreadId).toBe('thread-b')
})

it('B1 regression: scope switch resets a scrubbed controlled slider to the new latest', async () => {
  const props = wholeProps()
  const view = render(Explorer, props)
  const slider = (await screen.findByRole('slider', {
    name: 'Relationship time',
  })) as HTMLInputElement
  await fireEvent.input(slider, { target: { value: '2' } })
  expect(await screen.findByText(/As of scene 2 · Chapter 1/)).toBeTruthy()
  expect(props.explorer.slider).toMatchObject({ index: 2 })

  await view.rerender({ ...props, data: fixtureExplorerData('restricted'), scopeKey: 'restricted' })
  const cleared = (await screen.findByRole('slider', {
    name: 'Relationship time',
  })) as HTMLInputElement
  await waitFor(() => expect(cleared.value).toBe('4'))
  expect(cleared.getAttribute('aria-valuetext')).toContain('scene 4')
  expect(props.explorer.slider).toBeNull()
})

it('M1: Sana node clears token beat/thread; Wren node keeps it', async () => {
  const user = userEvent.setup()
  const props = wholeProps()
  render(Explorer, props)
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  await screen.findByText('Story thread: The brass token')
  expect(props.explorer.selectedBeatId).toBe('beat-token')

  await user.click(screen.getByRole('button', { name: 'Select Lúcia Vale in the atlas' }))
  expect(props.explorer.selectedBeatId).toBe('beat-token')
  expect(props.explorer.threadTitle).toBe('The brass token')

  await user.click(screen.getByRole('button', { name: 'Select Sana in the atlas' }))
  expect(props.explorer.selectedBeatId).toBeNull()
  expect(props.explorer.selectedThreadId).toBeNull()
  expect(props.explorer.threadTitle).toBeNull()
  expect(document.body.textContent).not.toContain('Story thread:')
  expect(document.body.textContent).not.toContain('A token changes hands · Chapter')
})

it('M1: ledger beat selected, then chapter-1 citation clears beat/thread per target', async () => {
  const user = userEvent.setup()
  const onOpenSource = vi.fn()
  const props = wholeProps()
  render(Explorer, { ...props, onOpenSource })
  const ledger = await screen.findByRole('option', { name: /The ledger opens/ })
  ledger.focus()
  await user.keyboard('{Enter}')
  await screen.findByText('Story thread: The ledger')
  expect(props.explorer.selectedBeatId).toBe('beat-ledger-opens')

  await user.click(screen.getByRole('button', { name: /Verified · Chapter 1/ }))
  expect(props.explorer.selectedBeatId).toBeNull()
  expect(props.explorer.selectedThreadId).toBeNull()
  expect(props.explorer.threadTitle).toBeNull()
  expect(props.explorer.highlightedPassage).toMatchObject({ chapter: 1 })
  expect(document.body.textContent).not.toContain('Story thread:')
})

it('every fixture transition quote is verbatim in its claimed chapter', () => {
  for (const scope of ['whole', 'restricted'] as const) {
    for (const transition of fixtureExplorerData(scope).transitions) {
      expect(
        books[0].chapters[transition.chapter - 1].text,
        `${transition.id} quote in chapter ${transition.chapter}`,
      ).toContain(transition.quote)
    }
  }
})

it('mention-only Teo resolves and shows in the selected panel', async () => {
  const user = userEvent.setup()
  const props = wholeProps()
  render(Explorer, {
    ...props,
    answerText: 'Teo is still in Reykjavík.',
    mentions: [{ text: 'Teo', resolved: true, character_id: 'teo' }],
  })
  await user.click(await screen.findByRole('button', { name: 'Select Teo from the answer' }))
  expect(props.explorer.selectedCharacterId).toBe('teo')
  expect(screen.getByRole('heading', { name: 'Teo' })).toBeTruthy()
  expect(screen.getAllByText(/Teo selected/).length).toBeGreaterThan(0)
  // Teo is mention-only in scenes, so he has no storyline lane.
  expect(screen.queryByRole('option', { name: /Teo/ })).toBeNull()
})

it('suggestions without a host handler resolve by name, or render as text', async () => {
  const user = userEvent.setup()
  const props = wholeProps()
  render(Explorer, { ...props, suggestions: ['Where is Mina?', 'Mina and Wren met?'] })
  const mina = await screen.findByRole('button', { name: 'Where is Mina?' })
  // Two distinct characters: not unambiguous, so plain text.
  expect(screen.queryByRole('button', { name: 'Mina and Wren met?' })).toBeNull()
  expect(screen.getByText('Mina and Wren met?')).toBeTruthy()
  await user.click(mina)
  expect(props.explorer.selectedCharacterId).toBe('mina')
})

it('mention click selects the character in storyline and relationships', async () => {
  const user = userEvent.setup()
  const props = wholeProps()
  render(Explorer, props)
  const mention = await screen.findByRole('button', { name: 'Select Mina from the answer' })
  await user.click(mention)
  expect(props.explorer.selectedCharacterId).toBe('mina')

  const storylineMina = await screen.findByRole('option', { name: /Mina/ })
  await waitFor(() => expect(storylineMina.getAttribute('aria-selected')).toBe('true'))
  const nodeMina = screen.getByRole('button', { name: 'Select Mina in the atlas' })
  expect(nodeMina.getAttribute('aria-pressed')).toBe('true')
  expect(screen.getAllByText(/Mina selected/).length).toBeGreaterThan(0)

  // The reverse direction syncs too: storyline and nodes write the store.
  const sana = screen.getByRole('option', { name: /^Sana/ })
  sana.focus()
  await user.keyboard('{Enter}')
  expect(props.explorer.selectedCharacterId).toBe('sana')
  await user.click(screen.getByRole('button', { name: 'Select Mina in the atlas' }))
  expect(props.explorer.selectedCharacterId).toBe('mina')
})

it('ambiguous and unresolved mentions are inert text, never buttons', async () => {
  const props = wholeProps()
  render(Explorer, { ...props, answerText: 'Mina met the Captain near Teo.' })
  expect(await screen.findByText('Captain')).toBeTruthy()
  expect(document.querySelector('.mention-inert')?.textContent).toBe('Captain')
  expect(screen.queryByRole('button', { name: /Captain/ })).toBeNull()
  expect(screen.queryByRole('button', { name: /Teo/ })).toBeNull()
  expect(screen.getByText(/near Teo\./)).toBeTruthy()
})

it('verified citation opens the exact passage and records the highlight', async () => {
  const user = userEvent.setup()
  const onOpenSource = vi.fn()
  const props = wholeProps()
  render(Explorer, { ...props, onOpenSource })
  const citation = await screen.findByRole('button', { name: /Verified · Chapter 1/ })
  await user.click(citation)
  expect(onOpenSource).toHaveBeenCalledWith(
    expect.objectContaining({
      chapter: 1,
      quote: 'A woman in a green coat set down a brass token.',
    }),
  )
  expect(props.explorer.highlightedPassage).toMatchObject({
    chapter: 1,
    quote: 'A woman in a green coat set down a brass token.',
  })
  // The App drawer path: the quote is verbatim in chapter 1, so a
  // real paragraph highlights (>0) instead of missing.
  const match = storylineMatchForTarget(
    onOpenSource.mock.calls[0][0] as Parameters<typeof storylineMatchForTarget>[0],
    books[0].chapters.length,
  )
  expect(match).toBeTruthy()
  const paragraphs = books[0].chapters[match!.index].text.split('\n\n')
  expect(paragraphs.filter((p) => p.includes(match!.paragraph)).length).toBeGreaterThan(0)
})

it('scope switch clears selection, labels, thread title, suggestions and moves focus to the heading', async () => {
  const user = userEvent.setup()
  const suggestions = ['Ask about Lúcia Vale?']
  const props = wholeProps()
  const view = render(Explorer, { ...props, suggestions })
  await screen.findByRole('button', { name: 'Select Wren from the answer' })
  await user.click(screen.getByRole('button', { name: 'Select Wren from the answer' }))
  // Whole scope knows her full name in the selected panel.
  expect((await screen.findAllByText(/Lúcia Vale selected/)).length).toBeGreaterThan(0)

  const beat = screen.getByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  await screen.findByText('Story thread: The brass token')

  const node = screen.getByRole('button', { name: 'Select Mina in the atlas' })
  node.focus()
  expect(document.activeElement).toBe(node)

  // Same stale suggestions array carried over on purpose, plus the
  // restricted data/answer for the new scope.
  await view.rerender({
    ...props,
    data: fixtureExplorerData('restricted'),
    scopeKey: 'restricted',
    suggestions,
  })

  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Atlas explorer' })))
  expect(props.explorer.selectedCharacterId).toBeNull()
  expect(props.explorer.selectedBeatId).toBeNull()
  expect(props.explorer.highlightedPassage).toBeNull()
  expect(props.explorer.suggestions).toEqual([])
  expect(props.explorer.threadTitle).toBeNull()

  const text = view.container.textContent ?? ''
  expect(text).not.toContain('Lúcia Vale')
  expect(text).not.toContain('Ask about Lúcia Vale?')
  expect(text).not.toContain('Story thread:')
  expect(text).not.toContain('A token changes hands · Chapter')

  // Restricted-only naming is shown instead.
  expect(await screen.findByRole('option', { name: /^Wren/ })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Select Wren in the atlas' })).toBeTruthy()
})

it('names the illustrations stage', async () => {
  const props = wholeProps()
  const data = fixtureExplorerData('whole')
  data.stages = [{ stage: 'illustrations', status: 'running', through_chapter: 0 }]
  render(Explorer, { ...props, data })
  expect(await screen.findByText('Illustrations stage: running')).toBeTruthy()
})

it('notes skipped chapters once instead of hiding the rest of the drawings', async () => {
  render(Explorer, {
    ...wholeProps(),
    illustrations: { through_chapter: 0, skipped_chapters: [2, 5], scenes: [], portraits: [] },
  })
  expect(await screen.findByText('2 chapters could not be drawn.')).toBeTruthy()
})

it('missing stages are shown clearly and detail is requested only on the explicit click', async () => {
  const user = userEvent.setup()
  const onRequestDetail = vi.fn(async () => {})
  const props = wholeProps()
  render(Explorer, {
    ...props,
    data: fixtureExplorerData('pending'),
    scopeKey: 'pending',
    onRequestDetail,
  })
  expect(await screen.findByText('Beats stage: not run yet')).toBeTruthy()
  expect(screen.getByText('Overview stage: committed')).toBeTruthy()
  expect(screen.getByText(/Scenes stage:/)).toBeTruthy()
  await screen.findByRole('option', { name: /Mina/ })
  expect(onRequestDetail).not.toHaveBeenCalled()

  // Moving the relationships slider must not request detail either.
  const slider = screen.getByRole('slider', { name: 'Relationship time' })
  await fireEvent.input(slider, { target: { value: '1' } })
  expect(onRequestDetail).not.toHaveBeenCalled()

  await user.click(screen.getByRole('button', { name: 'Request chapter detail' }))
  expect(onRequestDetail).toHaveBeenCalledTimes(1)
  expect(onRequestDetail).toHaveBeenCalledWith({ chapter: 1, scopeKey: 'pending' })
})

it('detail request failure surfaces an alert and keeps the button usable', async () => {
  const user = userEvent.setup()
  const onRequestDetail = vi.fn(async () => {
    throw new Error('Detail unavailable.')
  })
  const props = wholeProps()
  render(Explorer, { ...props, onRequestDetail })
  await screen.findByRole('button', { name: 'Request chapter detail' })
  await user.click(screen.getByRole('button', { name: 'Request chapter detail' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByText(/Detail unavailable/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Request chapter detail' })).toBeTruthy()
})

it('shared selection and slider survive an unmount/remount (mobile tab switch)', async () => {
  const user = userEvent.setup()
  const props = wholeProps()
  const first = render(Explorer, props)
  await user.click(await screen.findByRole('button', { name: 'Select Mina in the atlas' }))
  const slider = screen.getByRole('slider', { name: 'Relationship time' }) as HTMLInputElement
  await fireEvent.input(slider, { target: { value: '1' } })
  expect(await screen.findByText(/As of scene 1 · Chapter 1 · 1 edge/)).toBeTruthy()

  first.unmount()
  render(Explorer, props)

  expect(props.explorer.selectedCharacterId).toBe('mina')
  expect(props.explorer.slider).toMatchObject({ index: 1, sceneId: 'scene-1' })
  const remountedSlider = (await screen.findByRole('slider', {
    name: 'Relationship time',
  })) as HTMLInputElement
  expect(remountedSlider.value).toBe('1')
  expect(screen.getByText(/As of scene 1 · Chapter 1 · 1 edge/)).toBeTruthy()
  const mina = await screen.findByRole('option', { name: /Mina/ })
  await waitFor(() => expect(mina.getAttribute('aria-selected')).toBe('true'))
  expect(screen.getByRole('button', { name: 'Select Mina in the atlas' }).getAttribute('aria-pressed')).toBe('true')
})

it('partial scope slices relationships too: no later cast, edges or slider points', async () => {
  const props = wholeProps()
  const view = render(Explorer, { ...props, scopeKey: 'partial', partial: true })
  expect(await screen.findByText(/As of scene 4 · Chapter 2/)).toBeTruthy()
  const text = view.container.textContent ?? ''
  expect(text).not.toContain('estranged')
  expect(screen.queryByRole('button', { name: 'Select Rue in the atlas' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Select Mina in the atlas' })).toBeTruthy()
})

it('loading, empty and error states render without storyline content', async () => {
  const props = wholeProps()
  const loading = render(Explorer, { ...props, status: 'loading' })
  expect(await screen.findByText('Loading atlas…')).toBeTruthy()
  expect(screen.queryByRole('listbox', { name: 'Characters' })).toBeNull()
  loading.unmount()

  const empty = render(Explorer, {
    ...props,
    data: fixtureExplorerData('pending'),
    scopeKey: 'pending',
    status: 'empty',
  })
  expect(await screen.findByText('No atlas data in this scope yet.')).toBeTruthy()
  expect(screen.getByText('Overview stage: committed')).toBeTruthy()
  expect(screen.getByText(/Scenes stage:/)).toBeTruthy()
  empty.unmount()

  const onRetry = vi.fn()
  render(Explorer, { ...props, status: 'error', error: 'Atlas unavailable.', onRetry })
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByText(/Atlas unavailable/)).toBeTruthy()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  expect(onRetry).toHaveBeenCalledTimes(1)
})

it('says when the overview was read in parts and which chapters failed', async () => {
  const data = fixtureExplorerData('pending')
  const withParts = (status: string, last: string) => ({
    ...data,
    stages: [
      {
        stage: 'overview',
        status,
        parts: [
          { range_lo: 1, range_hi: 2, status: 'committed' },
          { range_lo: 3, range_hi: 4, status: last },
        ],
      },
    ],
  })
  const props = { ...wholeProps(), scopeKey: 'parts' }
  const view = render(Explorer, { ...props, data: withParts('committed', 'committed') })
  expect(await screen.findByText('Savant read this in 2 parts.')).toBeTruthy()
  await view.rerender({ ...props, data: withParts('failed', 'failed') })
  expect(await screen.findByText(/chapters 3 to 4 could not be read/)).toBeTruthy()
})

it('explains a failed atlas instead of only naming the stage', async () => {
  const data = fixtureExplorerData('pending')
  render(Explorer, {
    ...wholeProps(),
    data: { ...data, stages: [{ stage: 'overview', status: 'failed', through_chapter: 2 }] },
    scopeKey: 'failed',
    onStartExtraction: async () => {},
  })
  expect(await screen.findByText(/did not pass our checks, or never arrived/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Start atlas extraction' })).toBeTruthy()
})

it('shows truthful labels for running, failed and not-run stages', async () => {
  const data = fixtureExplorerData('pending')
  render(Explorer, {
    ...wholeProps(),
    data: {
      ...data,
      stages: [
        { stage: 'overview', status: 'committed', through_chapter: 2 },
        { stage: 'beats', status: 'running', through_chapter: 2 },
        { stage: 'scenes', status: 'pending', through_chapter: 2 },
        { stage: 'continuity', status: 'failed', through_chapter: 2 },
      ],
    },
    scopeKey: 'truthful',
  })
  expect(await screen.findByText('Overview stage: committed')).toBeTruthy()
  expect(screen.getByText('Beats stage: running')).toBeTruthy()
  expect(screen.getByText(/Scenes stage:/)).toBeTruthy()
  expect(screen.getByText('Continuity stage: failed')).toBeTruthy()
})

it('hides an empty storyline and empty relationships for real books while showing chronology', async () => {
  const base = fixtureExplorerData('pending')
  render(Explorer, {
    ...wholeProps(),
    data: {
      ...base,
      scenes: [],
      transitions: [],
      stages: [
        { stage: 'overview', status: 'committed', through_chapter: 2 },
        { stage: 'beats', status: 'committed', through_chapter: 2 },
        { stage: 'scenes', status: 'pending', through_chapter: 2 },
        { stage: 'continuity', status: 'committed', through_chapter: 2 },
      ],
    },
    scopeKey: 'no-scenes',
  })
  expect(await screen.findByText('Overview stage: committed')).toBeTruthy()
  expect(screen.getByText('Beats stage: committed')).toBeTruthy()
  expect(screen.getByText('Continuity stage: committed')).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Story chronology' })).toBeTruthy()
  expect(screen.getByText('Scenes stage: not run yet')).toBeTruthy()
  expect(screen.queryByText(/Scene extraction hasn't run/)).toBeNull()
  expect(screen.queryByText(/Relationship extraction hasn't run/)).toBeNull()
})
