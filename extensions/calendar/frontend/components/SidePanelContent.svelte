<script lang="ts">
  // SidePanelContent — month grid with ISO week numbers plus the agenda for
  // the 14 days from the picked day (today by default).
  //
  // Fetches its own window instead of using the `events` store: that one
  // belongs to CalendarPane and follows its visible range. Mounted only while
  // the panel is open, so a collapsed panel costs no queries. Weeks start on
  // Monday here because ISO week numbers count that way.

  import { onDestroy, onMount } from 'svelte'
  import { _, locale } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import { calendarSources } from '$extensions/calendar/frontend/stores/calendarSources.svelte'
  import { calendarView } from '$extensions/calendar/frontend/stores/calendarView.svelte'
  import { calendarSettings } from '$extensions/calendar/frontend/stores/calendarSettings.svelte'
  import { sidePanel } from '$extensions/calendar/frontend/stores/sidePanel.svelte'
  import { clockOptions } from '$extensions/calendar/frontend/lib/timeFormat'
  import { logger } from '$extensions/calendar/frontend/lib/logger'
  import { orderedWeekdays } from '$extensions/calendar/frontend/lib/weekStart'
  import { isoWeek } from '$extensions/calendar/frontend/lib/isoWeek'
  import { toTzDate } from '$extensions/calendar/frontend/lib/tzMath'
  import { setActiveExtension } from '$lib/stores/uiState.svelte'
  // @ts-ignore - wailsjs bindings
  import { Calendar_ListEventsInRange } from '$wailsjs/go/app/App.js'
  // @ts-ignore - wailsjs bindings
  import { EventsOn } from '$wailsjs/runtime/runtime.js'
  // @ts-ignore - wailsjs bindings
  import type { backend } from '$wailsjs/go/models'

  interface Props {
    onHide: () => void
  }

  let { onHide }: Props = $props()

  const AGENDA_DAYS = 14

  // ── Today and the picked day ────────────────────────────────────────
  let now = $state(Date.now())
  const todayMs = $derived(calendarView.startOfDay(new Date(now)).getTime())
  const startMs = $derived(
    sidePanel.pickedDay ? calendarView.startOfDay(sidePanel.pickedDay).getTime() : todayMs
  )

  // Month being browsed; null = the month of the picked day
  let browsedMonth = $state<Date | null>(null)
  const month = $derived(calendarView.startOfMonth(browsedMonth ?? new Date(startMs)))

  function pickDay(day: Date) {
    sidePanel.pickDay(day.getTime() === todayMs ? null : day)
    browsedMonth = null
  }

  function goToday() {
    sidePanel.pickDay(null)
    browsedMonth = null
  }

  function pageMonth(dir: -1 | 1) {
    browsedMonth = calendarView.addMonths(month, dir)
  }

  // ── Month grid ──────────────────────────────────────────────────────
  const weekdayLabels = $derived(
    orderedWeekdays(calendarSettings.effectiveWeekStart).map(day => $_(`calendar.month.weekdayShort.${day}`))
  )
  const weekColumns = $derived(calendarSettings.showWeekNumbers ? 'grid-cols-8' : 'grid-cols-7')

  const weeks = $derived.by(() => {
    const shownMonth = toTzDate(month).getMonth()
    const gridStart = calendarView.monthGridStart(month)
    return Array.from({ length: 6 }, (_week, w) => {
      const firstDay = calendarView.addDays(gridStart, w * 7)
      const days = Array.from({ length: 7 }, (_day, d) => {
        const date = calendarView.addDays(firstDay, d)
        const wall = toTzDate(date)
        return {
          date,
          label: wall.getDate(),
          isOtherMonth: wall.getMonth() !== shownMonth,
          isToday: date.getTime() === todayMs,
          isPicked: date.getTime() === startMs,
        }
      })
      return { number: isoWeek(toTzDate(days[3].date)), days }
    })
  })

  // ── Formatters (UI language + display timezone) ─────────────────────
  const timeZone = $derived(calendarSettings.effectiveTimezone)
  const monthFmt = $derived(new Intl.DateTimeFormat($locale || undefined, {
    month: 'long', year: 'numeric', timeZone,
  }))
  const dayFmt = $derived(new Intl.DateTimeFormat($locale || undefined, {
    weekday: 'long', day: 'numeric', month: 'short', timeZone,
  }))
  const timeFmt = $derived(new Intl.DateTimeFormat($locale || undefined, {
    ...clockOptions(calendarSettings.effectiveHour12), timeZone,
  }))

  // ── Agenda ──────────────────────────────────────────────────────────
  let instances = $state<backend.EventInstance[]>([])
  let syncCount = $state(0)
  let fetchId = 0

  async function fetchAgenda(calendarIDs: string[], from: Date) {
    const id = ++fetchId
    if (calendarIDs.length === 0) {
      instances = []
      return
    }
    const to = calendarView.addDays(from, AGENDA_DAYS)
    try {
      const result = await Calendar_ListEventsInRange(calendarIDs, from.getTime() / 1000, to.getTime() / 1000)
      // A newer request may have overtaken this one
      if (id === fetchId) instances = result || []
    } catch (err) {
      logger.warn(`sidePanel: fetching the agenda failed: ${err}`)
    }
  }

  // Debounced: a sync of several sources fires one event per source
  $effect(() => {
    void syncCount
    const ids = calendarSources.visibleCalendarIDs
    const from = new Date(startMs)
    const timer = setTimeout(() => void fetchAgenda(ids, from), 120)
    return () => clearTimeout(timer)
  })

  const agenda = $derived.by(() => {
    // An event that began before the window shows on the window's first day
    const rows = instances.map(instance => ({
      instance,
      dayMs: Math.max(startMs, calendarView.startOfDay(new Date(instance.instanceStartUnix * 1000)).getTime()),
    }))
    rows.sort((a, b) =>
      a.dayMs - b.dayMs
      || Number(b.instance.isAllDay) - Number(a.instance.isAllDay)
      || a.instance.instanceStartUnix - b.instance.instanceStartUnix
    )
    const days: { dayMs: number; instances: backend.EventInstance[] }[] = []
    for (const row of rows) {
      if (days.at(-1)?.dayMs !== row.dayMs) days.push({ dayMs: row.dayMs, instances: [] })
      days.at(-1)?.instances.push(row.instance)
    }
    return days
  })

  function timeLabel(instance: backend.EventInstance): string {
    if (instance.isAllDay) return $_('calendar.agenda.allDayPrefix')
    return timeFmt.format(new Date(instance.instanceStartUnix * 1000))
  }

  // Details live in the calendar pane; land there on the event's day
  function openEvent(instance: backend.EventInstance, dayMs: number) {
    calendarView.setAnchorDate(new Date(dayMs))
    calendarView.selectEvent(instance.id, instance)
    setActiveExtension('calendar')
  }

  let unsubSync: (() => void) | undefined
  let clock: ReturnType<typeof setInterval> | undefined
  onMount(() => {
    void calendarSources.load()
    unsubSync = EventsOn('calendar:sync-complete', () => { syncCount++ })
    clock = setInterval(() => { now = Date.now() }, 60_000)
  })
  onDestroy(() => {
    unsubSync?.()
    clearInterval(clock)
  })
</script>

<div class="flex min-h-0 min-w-0 flex-1 flex-col">
  <div class="flex items-center gap-0.5 px-2 pt-2">
    <h2 class="min-w-0 flex-1 truncate pl-1 text-sm font-semibold text-foreground">{monthFmt.format(month)}</h2>
    <button
      type="button"
      class="rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted"
      title={$_('calendar.viewSwitcher.prev')}
      aria-label={$_('calendar.viewSwitcher.prev')}
      onclick={() => pageMonth(-1)}
    >
      <Icon icon="mdi:chevron-left" class="h-4 w-4" />
    </button>
    <button
      type="button"
      class="rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted"
      title={$_('calendar.viewSwitcher.today')}
      aria-label={$_('calendar.viewSwitcher.today')}
      onclick={goToday}
    >
      <Icon icon="mdi:calendar-today" class="h-4 w-4" />
    </button>
    <button
      type="button"
      class="rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted"
      title={$_('calendar.viewSwitcher.next')}
      aria-label={$_('calendar.viewSwitcher.next')}
      onclick={() => pageMonth(1)}
    >
      <Icon icon="mdi:chevron-right" class="h-4 w-4" />
    </button>
    <button
      type="button"
      class="ml-1 rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted"
      title={$_('calendar.sidePanel.hide')}
      aria-label={$_('calendar.sidePanel.hide')}
      aria-expanded="true"
      onclick={onHide}
    >
      <Icon icon="mdi:chevron-double-right" class="h-4 w-4" />
    </button>
  </div>

  <div class="border-b border-border px-2 pb-2 pt-1">
    <div class="grid {weekColumns} text-center text-[10px] font-medium text-muted-foreground">
      {#if calendarSettings.showWeekNumbers}
        <div class="py-0.5">{$_('calendar.sidePanel.weekShort')}</div>
      {/if}
      {#each weekdayLabels as label, i (i)}
        <div class="py-0.5">{label}</div>
      {/each}
    </div>
    {#each weeks as week, w (w)}
      <div class="grid {weekColumns} items-center">
        {#if calendarSettings.showWeekNumbers}
          <div class="mr-1 border-r border-border text-center text-[10px] leading-7 text-muted-foreground">{week.number}</div>
        {/if}
        {#each week.days as day (day.date.getTime())}
          <button
            type="button"
            class="h-7 rounded-md text-xs transition-colors
                   {day.isPicked ? 'bg-primary text-primary-foreground' : 'hover:bg-muted'}
                   {!day.isPicked && day.isOtherMonth ? 'text-muted-foreground/50' : ''}
                   {!day.isPicked && !day.isOtherMonth ? 'text-foreground' : ''}
                   {day.isToday && !day.isPicked ? 'font-semibold ring-1 ring-inset ring-primary' : ''}"
            aria-label={dayFmt.format(day.date)}
            aria-pressed={day.isPicked}
            onclick={() => pickDay(day.date)}
          >
            {day.label}
          </button>
        {/each}
      </div>
    {/each}
  </div>

  <div class="min-h-0 flex-1 overflow-y-auto pb-2">
    {#each agenda as day (day.dayMs)}
      <h3 class="sticky top-0 border-b border-border bg-muted px-3 py-1.5 text-xs font-medium text-muted-foreground">
        {#if day.dayMs === todayMs}{`${$_('calendar.viewSwitcher.today')} · `}{/if}{dayFmt.format(new Date(day.dayMs))}
      </h3>
      {#each day.instances as instance, i (i)}
        <button
          type="button"
          class="flex w-full items-start gap-2 px-3 py-1.5 text-left transition-colors hover:bg-muted/50"
          title={[instance.summary, instance.location].filter(Boolean).join('\n')}
          onclick={() => openEvent(instance, day.dayMs)}
        >
          <span
            class="mt-1 h-2.5 w-2.5 shrink-0 rounded-full"
            style:background-color={calendarSources.colorOf(instance.calendarId)}
            aria-hidden="true"
          ></span>
          <span class="min-w-0 flex-1">
            <span class="block truncate text-sm text-foreground">{instance.summary || ''}</span>
            <span class="block truncate text-xs text-muted-foreground">
              {timeLabel(instance)}{instance.location ? ` · ${instance.location}` : ''}
            </span>
          </span>
        </button>
      {/each}
    {:else}
      <p class="m-3 text-xs text-muted-foreground">{$_('calendar.agenda.empty')}</p>
    {/each}
  </div>
</div>
