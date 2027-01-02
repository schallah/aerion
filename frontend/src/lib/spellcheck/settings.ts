// Applies the persisted spellcheck settings to the worker. Call on app startup
// (after loadSettings), whenever the settings change, and on composer mount.
// Disabled → tear the worker down (no squiggles). Enabled with an explicit
// language set → use it; empty set → fall back to the UI language + English.
import { get } from 'svelte/store'
import { locale } from 'svelte-i18n'
import { getSpellcheckEnabled, getSpellcheckLanguages, getSpellcheckCustomWords, setSpellcheckCustomWords } from '$lib/stores/settings.svelte'
import { AddSpellcheckCustomWord, RemoveSpellcheckCustomWord } from '$wailsjs/go/app/App.js'
import { appLocaleToDict } from './locales'
import { spellcheck } from './client'

// The effective default dictionary set when the user hasn't chosen one: the UI
// language (if spellcheckable) plus English. Used by both the engine and the
// settings UI so they agree on what's "on" out of the box.
export function defaultSpellcheckLanguages(): string[] {
  const ui = appLocaleToDict(get(locale) as string)
  return [...new Set([ui, 'en'].filter((c): c is string => !!c))]
}

export function syncSpellcheckLanguages(): void {
  if (!getSpellcheckEnabled()) {
    spellcheck.setLanguages([])
    return
  }
  const langs = getSpellcheckLanguages()
  spellcheck.setLanguages(langs.length ? langs : defaultSpellcheckLanguages())
  // Re-seed the (possibly freshly created) worker with the user dictionary.
  for (const w of getSpellcheckCustomWords()) spellcheck.addWord(w)
}

// How a new word is saved. The detached composer window has no App bindings and
// passes in its own.
let saveCustomWord: (word: string) => Promise<void> = AddSpellcheckCustomWord

export function setCustomWordSaver(save: (word: string) => Promise<void>): void {
  saveCustomWord = save
}

// Takes a word into this window's worker and store. Returns false when the
// word was known already.
export function learnCustomWord(word: string): boolean {
  spellcheck.addWord(word)
  if (getSpellcheckCustomWords().includes(word)) return false
  setSpellcheckCustomWords([...getSpellcheckCustomWords(), word])
  return true
}

// "Add to dictionary": learn the word and persist it.
export function addCustomWord(word: string): void {
  if (learnCustomWord(word)) saveCustomWord(word).catch(() => {})
}

// Remove a word from the user dictionary: drop it from the store + backend and
// tell the worker to flag it again.
export function removeCustomWord(word: string): void {
  setSpellcheckCustomWords(getSpellcheckCustomWords().filter((w) => w !== word))
  spellcheck.removeWord(word)
  RemoveSpellcheckCustomWord(word).catch(() => {})
}

// Live-apply settings changes only when a composer worker is already running
// (a composer is open). Otherwise do nothing — the worker stays lazy and the
// next composer mount applies the current settings. Keeps unrelated settings
// saves from spinning up the spellcheck worker.
export function syncSpellcheckLanguagesIfActive(): void {
  if (spellcheck.isActive) syncSpellcheckLanguages()
}
