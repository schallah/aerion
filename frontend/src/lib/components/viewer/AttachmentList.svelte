<script lang="ts">
  import Icon from '@iconify/svelte'
  import { GetAttachments, GetAttachmentThumbnails, GetEncryptedAttachmentThumbnails, SaveAttachmentAs, SaveAllAttachments, OpenAttachment, SaveEncryptedAttachmentAs, OpenEncryptedAttachment, SaveAllEncryptedAttachments, OpenFile, OpenFolder, IsDangerousAttachmentName } from '../../../../wailsjs/go/app/App'
  import { ConfirmDialog } from '$lib/components/ui/confirm-dialog'
  // @ts-ignore - wailsjs path
  import { message as messageModels } from '../../../../wailsjs/go/models'
  import { toasts } from '$lib/stores/toast'
  import { _ } from '$lib/i18n'

  // Decrypted attachment metadata (from encrypted messages, not in DB)
  interface DecryptedAttachment {
    filename: string
    contentType: string
    size: number
    isInline: boolean
    contentId: string
  }

  interface Props {
    messageId: string
    encryptedAttachments?: DecryptedAttachment[]
  }

  let { messageId, encryptedAttachments }: Props = $props()

  // State
  let attachments = $state<messageModels.Attachment[]>([])
  let loading = $state(false)
  let downloadingIds = $state<Set<string>>(new Set())
  let savingAll = $state(false)
  // Previews (data URLs) of image and PDF attachments, by attachment ID, or by list
  // position for encrypted messages. LOCKED for a PDF that needs a password.
  const LOCKED = 'locked'
  let thumbnails = $state<Record<string, string>>({})

  // Determine if we're in encrypted mode
  let isEncrypted = $derived(encryptedAttachments != null && encryptedAttachments.length > 0)

  // Unicode direction-override characters can make "invoice\u202Efdp.exe"
  // read as "invoiceexe.pdf"; never show a name with them in it.
  const BIDI_CONTROLS = /[\u202A-\u202E\u2066-\u2069\u200E\u200F\u061C]/g
  function displayName(name: string): string {
    return name.replace(BIDI_CONTROLS, '')
  }

  // Program-like attachments (exe, bat, js, sh, app, ...) are never opened
  // without an explicit confirmation. The backend refuses them too; this
  // dialog is what makes the refusal a question instead of an error.
  let showDangerousDialog = $state(false)
  let dangerousName = $state('')
  let pendingOpen: (() => Promise<void>) | null = null

  async function openGuarded(filename: string, open: (confirmed: boolean) => Promise<void>) {
    if (await IsDangerousAttachmentName(filename)) {
      dangerousName = displayName(filename)
      pendingOpen = () => open(true)
      showDangerousDialog = true
      return
    }
    await open(false)
  }

  function confirmDangerousOpen() {
    showDangerousDialog = false
    const run = pendingOpen
    pendingOpen = null
    run?.().catch((err: unknown) => {
      console.error('Failed to open attachment:', err)
      toasts.error($_('toast.failedToOpenAttachment', { values: { filename: dangerousName } }))
    })
  }

  function cancelDangerousOpen() {
    showDangerousDialog = false
    pendingOpen = null
  }

  // Load attachments when messageId changes (only for non-encrypted)
  $effect(() => {
    if (encryptedAttachments && encryptedAttachments.length > 0) {
      attachments = []
      return
    }
    if (messageId) {
      loadAttachments(messageId)
    } else {
      attachments = []
    }
  })

  async function loadAttachments(msgId: string) {
    loading = true
    try {
      const result = await GetAttachments(msgId)
      attachments = result || []
    } catch (err) {
      console.error('Failed to load attachments:', err)
      attachments = []
    } finally {
      loading = false
    }
  }

  // Previews arrive after the list. The short wait keeps skimming through
  // messages from fetching each of them.
  const THUMBNAIL_DELAY_MS = 300

  $effect(() => {
    const msgId = messageId
    const encrypted = isEncrypted
    const names = encrypted ? encryptedAttachments! : attachments
    thumbnails = {}
    if (!msgId || !names.some(mayHavePreview)) return

    let stale = false
    const timer = setTimeout(async () => {
      try {
        const result = encrypted
          ? Object.fromEntries((await GetEncryptedAttachmentThumbnails(msgId) || []).entries())
          : await GetAttachmentThumbnails(msgId)
        if (!stale) thumbnails = result || {}
      } catch (err) {
        // Not worth a message: the file icons stay
        console.debug('No attachment previews:', err)
      }
    }, THUMBNAIL_DELAY_MS)

    return () => {
      stale = true
      clearTimeout(timer)
    }
  })

  // Only avoids pointless calls; the backend looks at the content itself
  function mayHavePreview(att: { filename: string; contentType: string }): boolean {
    return isPDF(att) || att.contentType.startsWith('image/') || /\.(jpe?g|png|gif|webp|tiff?)$/i.test(att.filename)
  }

  function isPDF(att: { filename: string; contentType: string }): boolean {
    return att.contentType === 'application/pdf' || /\.pdf$/i.test(att.filename)
  }

  async function handleDownload(att: messageModels.Attachment) {
    downloadingIds = new Set([...downloadingIds, att.id])
    try {
      const path = await SaveAttachmentAs(att.id)
      if (path) {
        toasts.success($_('toast.attachmentSaved', { values: { filename: displayName(att.filename) } }), [
          {
            label: $_('attachment.openFile'),
            onClick: () => openGuarded(att.filename, (confirmed) => OpenFile(path, confirmed))
          },
          {
            label: $_('attachment.showInFolder'),
            onClick: () => OpenFolder(path)
          }
        ])
      }
    } catch (err) {
      console.error('Failed to save attachment:', err)
      toasts.error($_('toast.failedToSaveAttachment', { values: { filename: displayName(att.filename) } }))
    } finally {
      downloadingIds = new Set([...downloadingIds].filter(id => id !== att.id))
    }
  }

  async function handleOpen(att: messageModels.Attachment) {
    downloadingIds = new Set([...downloadingIds, att.id])
    try {
      await openGuarded(att.filename, (confirmed) => OpenAttachment(att.id, confirmed))
    } catch (err) {
      console.error('Failed to open attachment:', err)
      toasts.error($_('toast.failedToOpenAttachment', { values: { filename: displayName(att.filename) } }))
    } finally {
      downloadingIds = new Set([...downloadingIds].filter(id => id !== att.id))
    }
  }

  async function handleEncryptedDownload(att: DecryptedAttachment) {
    const key = att.filename
    downloadingIds = new Set([...downloadingIds, key])
    try {
      const path = await SaveEncryptedAttachmentAs(messageId, att.filename)
      if (path) {
        toasts.success($_('toast.attachmentSaved', { values: { filename: displayName(att.filename) } }), [
          {
            label: $_('attachment.openFile'),
            onClick: () => openGuarded(att.filename, (confirmed) => OpenFile(path, confirmed))
          },
          {
            label: $_('attachment.showInFolder'),
            onClick: () => OpenFolder(path)
          }
        ])
      }
    } catch (err) {
      console.error('Failed to save encrypted attachment:', err)
      toasts.error($_('toast.failedToSaveAttachment', { values: { filename: displayName(att.filename) } }))
    } finally {
      downloadingIds = new Set([...downloadingIds].filter(id => id !== key))
    }
  }

  async function handleEncryptedOpen(att: DecryptedAttachment) {
    const key = att.filename
    downloadingIds = new Set([...downloadingIds, key])
    try {
      await openGuarded(att.filename, (confirmed) => OpenEncryptedAttachment(messageId, att.filename, confirmed))
    } catch (err) {
      console.error('Failed to open encrypted attachment:', err)
      toasts.error($_('toast.failedToOpenAttachment', { values: { filename: displayName(att.filename) } }))
    } finally {
      downloadingIds = new Set([...downloadingIds].filter(id => id !== key))
    }
  }

  async function handleSaveAll() {
    savingAll = true
    try {
      if (isEncrypted) {
        const folder = await SaveAllEncryptedAttachments(messageId)
        if (folder) {
          toasts.success($_('toast.attachmentsSaved', { values: { count: encryptedAttachments!.length } }), [
            {
              label: $_('attachment.openFolder'),
              onClick: () => OpenFolder(folder)
            }
          ])
        }
      } else {
        const folder = await SaveAllAttachments(messageId)
        if (folder) {
          toasts.success($_('toast.attachmentsSaved', { values: { count: attachments.length } }), [
            {
              label: $_('attachment.openFolder'),
              onClick: () => OpenFolder(folder)
            }
          ])
        }
      }
    } catch (err) {
      console.error('Failed to save all attachments:', err)
      toasts.error($_('toast.failedToSaveAttachments'))
    } finally {
      savingAll = false
    }
  }

  function getFileIcon(contentType: string): string {
    if (contentType.startsWith('image/')) return 'mdi:file-image'
    if (contentType.startsWith('video/')) return 'mdi:file-video'
    if (contentType.startsWith('audio/')) return 'mdi:file-music'
    if (contentType === 'application/pdf') return 'mdi:file-pdf-box'
    if (contentType.includes('word') || contentType === 'application/msword') return 'mdi:file-word'
    if (contentType.includes('excel') || contentType === 'application/vnd.ms-excel') return 'mdi:file-excel'
    if (contentType.includes('powerpoint') || contentType === 'application/vnd.ms-powerpoint') return 'mdi:file-powerpoint'
    if (contentType.includes('zip') || contentType.includes('compressed')) return 'mdi:folder-zip'
    if (contentType === 'text/plain') return 'mdi:file-document-outline'
    if (contentType === 'text/html') return 'mdi:language-html5'
    return 'mdi:file'
  }

  function formatSize(bytes: number): string {
    if (bytes === 0) return '0 B'
    const k = 1024
    const sizes = ['B', 'KB', 'MB', 'GB']
    const i = Math.floor(Math.log(bytes) / Math.log(k))
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
  }
</script>

{#snippet preview(att: { filename: string; contentType: string }, thumbnail: string | undefined)}
  <div class="relative flex-shrink-0 w-10 h-10 rounded-md bg-primary/10 flex items-center justify-center overflow-hidden">
    {#if thumbnail === LOCKED}
      <Icon icon={getFileIcon(att.contentType)} class="w-5 h-5 text-primary" />
      <span class="absolute inset-0 flex items-end justify-end p-0.5" role="img" title={$_('attachment.passwordProtected')} aria-label={$_('attachment.passwordProtected')}>
        <Icon icon="mdi:lock" class="w-3.5 h-3.5 text-foreground" />
      </span>
    {:else if thumbnail}
      <!-- The head of a page says more about it than its middle -->
      <img src={thumbnail} alt="" class="w-full h-full object-cover {isPDF(att) ? 'object-top' : ''}" draggable="false" />
    {:else}
      <Icon icon={getFileIcon(att.contentType)} class="w-5 h-5 text-primary" />
    {/if}
  </div>
{/snippet}

{#if loading && !isEncrypted}
  <div class="flex items-center gap-2 text-sm text-muted-foreground">
    <Icon icon="mdi:loading" class="w-4 h-4 animate-spin" />
    Loading attachments...
  </div>
{:else if isEncrypted && encryptedAttachments && encryptedAttachments.length > 0}
  <div class="space-y-2">
    {#each encryptedAttachments as att, index (att.filename)}
      {@const isDownloading = downloadingIds.has(att.filename)}
      <div class="flex items-center gap-3 p-2 rounded-md border border-border bg-muted/30 hover:bg-muted/50 transition-colors group">
        {@render preview(att, thumbnails[index])}
        <div class="flex-1 min-w-0">
          <div class="font-medium text-sm text-foreground truncate" title={displayName(att.filename)}>
            {displayName(att.filename)}
          </div>
          <div class="text-xs text-muted-foreground">
            {formatSize(att.size)}
          </div>
        </div>
        <div class="flex items-center gap-1 flex-shrink-0">
          {#if isDownloading}
            <div class="p-2">
              <Icon icon="mdi:loading" class="w-4 h-4 animate-spin text-muted-foreground" />
            </div>
          {:else}
            <button
              class="p-2 rounded-md hover:bg-muted transition-colors opacity-0 group-hover:opacity-100"
              title={$_('attachment.open')}
              onclick={() => handleEncryptedOpen(att)}
            >
              <Icon icon="mdi:open-in-new" class="w-4 h-4 text-muted-foreground" />
            </button>
            <button
              class="p-2 rounded-md hover:bg-muted transition-colors opacity-0 group-hover:opacity-100"
              title={$_('attachment.download')}
              onclick={() => handleEncryptedDownload(att)}
            >
              <Icon icon="mdi:download" class="w-4 h-4 text-muted-foreground" />
            </button>
          {/if}
        </div>
      </div>
    {/each}

    {#if encryptedAttachments.length > 1}
      <button
        class="flex items-center gap-2 px-3 py-2 text-sm text-muted-foreground hover:text-foreground hover:bg-muted rounded-md transition-colors w-full justify-center border border-dashed border-border"
        onclick={handleSaveAll}
        disabled={savingAll}
      >
        {#if savingAll}
          <Icon icon="mdi:loading" class="w-4 h-4 animate-spin" />
          {$_('attachment.saving')}
        {:else}
          <Icon icon="mdi:download-multiple" class="w-4 h-4" />
          {$_('attachment.saveAll', { values: { count: encryptedAttachments.length } })}
        {/if}
      </button>
    {/if}
  </div>
{:else if attachments.length > 0}
  <div class="space-y-2">
    {#each attachments as att (att.id)}
      {@const isDownloading = downloadingIds.has(att.id)}
      <div class="flex items-center gap-3 p-2 rounded-md border border-border bg-muted/30 hover:bg-muted/50 transition-colors group">
        {@render preview(att, thumbnails[att.id])}
        <div class="flex-1 min-w-0">
          <div class="font-medium text-sm text-foreground truncate" title={displayName(att.filename)}>
            {displayName(att.filename)}
          </div>
          <div class="text-xs text-muted-foreground">
            {formatSize(att.size)}
            {#if att.isInline}
              <span class="ml-2 text-primary">{$_('attachment.inline')}</span>
            {/if}
          </div>
        </div>
        <div class="flex items-center gap-1 flex-shrink-0">
          {#if isDownloading}
            <div class="p-2">
              <Icon icon="mdi:loading" class="w-4 h-4 animate-spin text-muted-foreground" />
            </div>
          {:else}
            <button
              class="p-2 rounded-md hover:bg-muted transition-colors opacity-0 group-hover:opacity-100"
              title={$_('attachment.open')}
              onclick={() => handleOpen(att)}
            >
              <Icon icon="mdi:open-in-new" class="w-4 h-4 text-muted-foreground" />
            </button>
            <button
              class="p-2 rounded-md hover:bg-muted transition-colors opacity-0 group-hover:opacity-100"
              title={$_('attachment.download')}
              onclick={() => handleDownload(att)}
            >
              <Icon icon="mdi:download" class="w-4 h-4 text-muted-foreground" />
            </button>
          {/if}
        </div>
      </div>
    {/each}

    {#if attachments.length > 1}
      <button
        class="flex items-center gap-2 px-3 py-2 text-sm text-muted-foreground hover:text-foreground hover:bg-muted rounded-md transition-colors w-full justify-center border border-dashed border-border"
        onclick={handleSaveAll}
        disabled={savingAll}
      >
        {#if savingAll}
          <Icon icon="mdi:loading" class="w-4 h-4 animate-spin" />
          {$_('attachment.saving')}
        {:else}
          <Icon icon="mdi:download-multiple" class="w-4 h-4" />
          {$_('attachment.saveAll', { values: { count: attachments.length } })}
        {/if}
      </button>
    {/if}
  </div>
{/if}

<ConfirmDialog
  bind:open={showDangerousDialog}
  title={$_('attachment.dangerousTitle')}
  description={$_('attachment.dangerousDescription', { values: { filename: dangerousName } })}
  confirmLabel={$_('attachment.openAnyway')}
  variant="destructive"
  onConfirm={confirmDangerousOpen}
  onCancel={cancelDangerousOpen}
/>
