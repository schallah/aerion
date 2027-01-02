/// <reference lib="webworker" />
// Spellcheck worker: runs Hunspell (WebAssembly) off the main thread. It has to
// be the real Hunspell: German, Dutch and Norwegian dictionaries build compound
// words ("Öffnungszeiten") from rules that JS reimplementations don't support.
// Dictionaries are fetched lazily as static assets (/spellcheck/<locale>.{aff,dic})
// only when a language is enabled. A word is considered correct if it is valid
// in ANY enabled dictionary (multi-language model), so mixing languages in one
// message doesn't produce false positives.
import { createHunspellFromStrings, type Hunspell } from 'hunspell-wasm'
import { gunzipSync } from 'fflate'

const spells = new Map<string, Hunspell>()
const loading = new Map<string, Promise<void>>()
const customWords = new Set<string>()
let enabled: string[] = []

// Fetches a dictionary asset and returns UTF-8 text. The asset is gzipped on
// disk, but a dev server may serve it with Content-Encoding: gzip (the webview
// then hands us already-decompressed bytes), while the production asset server
// returns the raw gzip. Detect via the gzip magic number (1f 8b) and only
// decompress when it's actually gzipped. fflate (pure JS) is used rather than
// the native DecompressionStream so it works on webkit2gtk < 2.42 too.
async function fetchDictText(url: string): Promise<string> {
  const res = await fetch(url)
  if (!res.ok) throw new Error(`fetch ${url}: ${res.status}`)
  const buf = new Uint8Array(await res.arrayBuffer())
  const gzipped = buf.length > 1 && buf[0] === 0x1f && buf[1] === 0x8b
  return new TextDecoder('utf-8').decode(gzipped ? gunzipSync(buf) : buf)
}

async function load(locale: string): Promise<void> {
  if (spells.has(locale)) return
  let p = loading.get(locale)
  if (!p) {
    p = (async () => {
      const [aff, dic] = await Promise.all([
        fetchDictText(`/spellcheck/${locale}.aff.gz`),
        fetchDictText(`/spellcheck/${locale}.dic.gz`),
      ])
      const spell = await createHunspellFromStrings(aff, dic)
      for (const w of customWords) spell.addWord(w)
      spells.set(locale, spell)
    })()
    loading.set(locale, p)
  }
  await p
}

// Most dictionaries map the typographic apostrophe to the plain one themselves;
// the Italian one doesn't and would reject every "dell’ufficio".
function isCorrect(spell: Hunspell, word: string): boolean {
  return spell.testSpelling(word) || (word.includes('’') && spell.testSpelling(word.replaceAll('’', "'")))
}

function isMisspelled(word: string): boolean {
  let anyLoaded = false
  for (const locale of enabled) {
    const spell = spells.get(locale)
    if (!spell) continue
    anyLoaded = true
    if (isCorrect(spell, word)) return false
  }
  // Don't flag anything until at least one enabled dictionary has loaded.
  return anyLoaded
}

const MAX_SUGGESTIONS = 8

function suggestIn(spell: Hunspell, word: string): string[] {
  // A leading hyphen marks a word ending ("-standart"), not a correction.
  const suggestions = spell.getSpellingSuggestions(word).filter((s) => s !== word && !s.startsWith('-'))
  // Hunspell doesn't offer the capitalized form of a compound word, yet a
  // lowercase noun ("öffnungszeiten") is a common mistake in German.
  const capitalized = word[0].toUpperCase() + word.slice(1)
  return capitalized !== word && isCorrect(spell, capitalized) ? [capitalized, ...suggestions] : suggestions
}

// Suggestions of all enabled dictionaries, best first. They are interleaved so
// that the first language can't crowd out the others.
function suggestFor(word: string): string[] {
  const lists = enabled.map((locale) => {
    const spell = spells.get(locale)
    return spell ? suggestIn(spell, word) : []
  })
  const result = new Set<string>()
  for (let rank = 0; lists.some((list) => rank < list.length); rank++) {
    for (const list of lists) {
      if (rank < list.length) result.add(list[rank])
    }
  }
  return [...result].slice(0, MAX_SUGGESTIONS)
}

// Loads the enabled dictionaries and reports the result to the main thread.
async function activate(): Promise<void> {
  try {
    await Promise.all(enabled.map(load))
  } catch (err) {
    post({ type: 'error', message: `dict load failed: ${(err as Error)?.message ?? err}` })
    return
  }
  // selfTest: with a dictionary loaded, "teh" must read as misspelled.
  post({ type: 'ready', locales: enabled, loaded: [...spells.keys()], selfTest: isMisspelled('teh') })
}

function post(message: unknown): void {
  ;(self as unknown as DedicatedWorkerGlobalScope).postMessage(message)
}

self.onmessage = async (e: MessageEvent) => {
  const msg = e.data
  switch (msg.type) {
    case 'setLanguages': {
      enabled = msg.locales as string[]
      await activate()
      return
    }
    case 'check': {
      const misspelled = (msg.words as string[]).filter(isMisspelled)
      post({ type: 'checked', id: msg.id, misspelled })
      return
    }
    case 'suggest': {
      post({ type: 'suggested', id: msg.id, suggestions: suggestFor(msg.word) })
      return
    }
    case 'addWord': {
      customWords.add(msg.word)
      for (const spell of spells.values()) spell.addWord(msg.word)
      return
    }
    case 'removeWord': {
      customWords.delete(msg.word)
      // Hunspell's own remove marks the word as forbidden, even one that the
      // dictionary accepts by itself. Load the dictionaries afresh instead.
      for (const spell of spells.values()) spell.dispose()
      spells.clear()
      loading.clear()
      await activate()
      return
    }
  }
}
