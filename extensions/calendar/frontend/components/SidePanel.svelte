<script lang="ts">
  // SidePanel — calendar strip at the right edge of the mail view: a small
  // month with week numbers and the agenda below. Collapses to a narrow bar
  // with one button, resizes by dragging its left edge.
  //
  // When the window is too narrow to keep the mail readable next to it, the
  // panel stays collapsed and its button opens it on top of the mail instead.
  // That overlay state is not persisted, so the docked panel is back as soon
  // as there is room again.

  import { _ } from 'svelte-i18n'
  import Icon from '@iconify/svelte'
  import SidePanelContent from './SidePanelContent.svelte'
  import { sidePanel, SIDE_PANEL_MAX } from '$extensions/calendar/frontend/stores/sidePanel.svelte'

  interface Props {
    /** Width in px that the mail viewer and this panel share. */
    room: number
  }

  let { room }: Props = $props()

  // Least width the mail viewer keeps while the panel is docked: what its
  // toolbar needs to show every button
  const VIEWER_MIN = 480

  let overlayOpen = $state(false)
  let resizing = $state(false)

  const fits = $derived(room - sidePanel.width >= VIEWER_MIN)
  const visible = $derived(fits ? sidePanel.open : overlayOpen)

  function toggle() {
    if (!fits) {
      overlayOpen = !overlayOpen
      return
    }
    sidePanel.setOpen(!sidePanel.open)
  }

  // Pointer capture keeps the drag alive over the mail body's iframe
  function startResize(e: PointerEvent & { currentTarget: HTMLElement }) {
    if (e.button !== 0) return
    e.preventDefault()
    e.currentTarget.setPointerCapture(e.pointerId)
    resizing = true
  }

  function resize(e: PointerEvent) {
    if (!resizing) return
    const max = fits ? room - VIEWER_MIN : SIDE_PANEL_MAX
    sidePanel.setWidth(window.innerWidth - e.clientX, max)
  }

  function endResize() {
    if (!resizing) return
    resizing = false
    sidePanel.saveWidth()
  }

  // Enter and Space belong to the focused button in here. The mail view's
  // global key handler would otherwise open or check a message with them.
  function keepButtonKeys(e: KeyboardEvent) {
    if (e.key === 'Enter' || e.key === ' ') e.stopPropagation()
  }
</script>

{#if sidePanel.enabled && visible}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <aside
    class="flex border-l border-border bg-background
           {fits ? 'relative flex-shrink-0' : 'absolute inset-y-0 right-0 z-20 shadow-xl'}"
    style:width={`${sidePanel.width}px`}
    aria-label={$_('calendar.sidebar.title')}
    onkeydown={keepButtonKeys}
  >
    <button
      type="button"
      tabindex="-1"
      class="absolute inset-y-0 left-0 z-10 w-1 cursor-col-resize touch-none border-0 p-0 transition-colors
             hover:bg-primary/20 {resizing ? 'bg-primary/40' : ''}"
      aria-label={$_('calendar.sidePanel.resize')}
      onpointerdown={startResize}
      onpointermove={resize}
      onpointerup={endResize}
      onlostpointercapture={endResize}
    ></button>
    <SidePanelContent onHide={toggle} />
  </aside>
{:else if sidePanel.enabled}
  <!-- Opaque and above the viewer, whose toolbar can overflow in small windows -->
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <aside
    class="relative z-10 flex w-8 flex-shrink-0 flex-col items-center border-l border-border bg-background pt-2"
    aria-label={$_('calendar.sidebar.title')}
    onkeydown={keepButtonKeys}
  >
    <button
      type="button"
      class="rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
      title={$_('calendar.sidePanel.show')}
      aria-label={$_('calendar.sidePanel.show')}
      aria-expanded="false"
      onclick={toggle}
    >
      <Icon icon="mdi:calendar-month" class="h-5 w-5" />
    </button>
  </aside>
{/if}
