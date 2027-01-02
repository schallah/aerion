/** Returns the i18n key for an error of GetDraft. */
export function draftErrorKey(err: unknown): string {
  // Text of errDraftNotDecrypted in app/draft.go
  return String(err).includes('draft cannot be decrypted')
    ? 'composer.draftNotDecrypted'
    : 'composer.failedToLoadDraft'
}
