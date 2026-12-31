/** ISO 8601 week number of the week starting at `monday`. Reads the local
 *  getters, so pass a wall-clock Date (toTzDate). The week belongs to the year
 *  its Thursday falls in; week 1 is the one with the year's first Thursday. */
export function isoWeekOfMonday(monday: Date): number {
  const thursday = new Date(Date.UTC(monday.getFullYear(), monday.getMonth(), monday.getDate() + 3))
  const dayOfYear = (thursday.getTime() - Date.UTC(thursday.getUTCFullYear(), 0, 1)) / 86_400_000
  return Math.floor(dayOfYear / 7) + 1
}
