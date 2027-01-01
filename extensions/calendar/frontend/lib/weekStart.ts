// First day of the week, shared by every calendar surface that shows weeks.
// The user's choice lives in calendarSettings (weekStart: 'auto' | 'monday' |
// 'sunday'). Pure functions — no Svelte, no store imports (#444).

export type WeekStartPref = 'auto' | 'monday' | 'sunday'

/** Date.getDay() value of the first day of the week. */
export type FirstWeekday = 0 | 1

// Not in TypeScript's lib yet. Older WebKit has the property, newer the method.
type LocaleWithWeekInfo = Intl.Locale & {
  getWeekInfo?: () => { firstDay: number }
  weekInfo?: { firstDay: number }
}

/** Resolve the preference to a concrete day. 'auto' follows what the UI
 *  language implies (en → Sunday, de → Monday …). */
export function resolveWeekStart(pref: WeekStartPref, locale: string | null | undefined): FirstWeekday {
  switch (pref) {
    case 'monday':
      return 1
    case 'sunday':
      return 0
    default: {
      const loc: LocaleWithWeekInfo = new Intl.Locale(locale || navigator.language || 'en')
      const info = loc.getWeekInfo?.() ?? loc.weekInfo
      return info?.firstDay === 1 ? 1 : 0
    }
  }
}

const WEEKDAYS = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'] as const

/** i18n suffixes of calendar.month.weekdayShort.*, in display order. */
export function orderedWeekdays(first: FirstWeekday): string[] {
  return WEEKDAYS.map((_day, i) => WEEKDAYS[(i + first) % 7])
}
