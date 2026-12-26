<script lang="ts">
  import { createWant, type Title } from './api';

  /**
   * A + that wishes for a Blu-ray/UHD upgrade of a movie owned only on DVD,
   * like the one in a series list; "upgrade on wishlist" once wished for.
   */
  let { title }: { title: Title } = $props();

  // TMDB ids wished for here, since the title prop only changes on the next load.
  let added = $state<number[]>([]);
  let adding = $state(false);
  let failed = $state<string | null>(null);

  const wanted = $derived(title.wanted || (title.tmdb_id !== null && added.includes(title.tmdb_id)));

  async function wish() {
    const id = title.tmdb_id;
    if (id === null) return;
    adding = true;
    failed = null;
    try {
      await createWant(title);
      added.push(id);
    } catch (e) {
      failed = e instanceof Error ? e.message : String(e);
    } finally {
      adding = false;
    }
  }
</script>

{#if title.tmdb_id !== null}
  {#if wanted}
    <a class="muted" href="#/wishlist">upgrade on wishlist</a>
  {:else}
    <button
      class="wish"
      class:failed
      title={failed ? `Could not add to the wishlist: ${failed}` : 'Add a Blu-ray/UHD upgrade to the wishlist'}
      aria-label="Add an upgrade of {title.title} to the wishlist"
      disabled={adding}
      onclick={wish}>+</button
    >
  {/if}
{/if}

<style>
  .muted {
    color: var(--muted);
    font-weight: 400;
  }

  .wish {
    width: 1.5rem;
    height: 1.5rem;
    padding: 0;
    border: 1px solid var(--muted);
    border-radius: 50%;
    background: none;
    color: var(--muted);
    font: inherit;
    font-size: 0.9rem;
    line-height: 1;
    cursor: pointer;
    vertical-align: middle;
  }

  .wish:hover,
  .wish:focus-visible {
    color: var(--link);
    border-color: var(--link);
  }

  .wish:disabled {
    cursor: progress;
  }

  .wish.failed {
    color: var(--danger);
    border-color: var(--danger);
  }
</style>
