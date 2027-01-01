/** ISO 8601 week number of the week (Monday to Sunday) `day` falls in. Reads the
 *  local getters, so pass a wall-clock Date (toTzDate). The week belongs to the
 *  year its Thursday falls in; week 1 is the one with the year's first Thursday.
 *
 *  For a displayed week pass its middle day: it is in the same ISO week no matter
 *  whether the row starts on Sunday or Monday. */
export function isoWeek(day: Date): number {
  const daysSinceMonday = (day.getDay() + 6) % 7
  const thursday = new Date(Date.UTC(day.getFullYear(), day.getMonth(), day.getDate() - daysSinceMonday + 3))
  const dayOfYear = (thursday.getTime() - Date.UTC(thursday.getUTCFullYear(), 0, 1)) / 86_400_000
  return Math.floor(dayOfYear / 7) + 1
}
