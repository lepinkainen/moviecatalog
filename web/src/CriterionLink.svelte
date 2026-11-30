<script lang="ts">
  import type { CriterionEdition } from './api';

  /**
   * Links to a movie's Criterion Collection releases ("Criterion #2").
   * owned: a disc on the shelf is a Criterion edition; shown even when the
   * movie is not on the imported list.
   * upgrade: the best copy owned is a DVD that is not a Criterion edition,
   * so say it is worth replacing.
   */
  let {
    editions,
    owned = false,
    upgrade = false,
  }: { editions: CriterionEdition[]; owned?: boolean; upgrade?: boolean } = $props();

  const prefix = $derived(owned ? 'Own ' : upgrade ? 'Upgrade: ' : '');
  const hint = $derived(
    owned
      ? 'You own the Criterion Collection edition'
      : upgrade
        ? 'There is a Criterion Collection edition: worth the upgrade'
        : 'There is a Criterion Collection edition',
  );
</script>

{#each editions as e (e.url)}
  <a class="criterion" class:owned class:upgrade={upgrade && !owned} href={e.url} target="_blank" rel="noopener" title={hint}
    >{prefix}Criterion{#if e.spine !== null}&nbsp;#{e.spine}{/if}</a
  >
{:else}
  {#if owned}<span class="criterion owned" title={hint}>Own Criterion</span>{/if}
{/each}

<style>
  .criterion {
    display: inline-block;
    padding: 0 0.35em;
    border: 1px solid currentColor;
    border-radius: 0.25rem;
    font-size: 0.8em;
    line-height: 1.5;
    white-space: nowrap;
    text-decoration: none;
    color: var(--muted);
  }

  a.criterion:hover {
    color: var(--text);
  }

  .criterion.upgrade {
    color: var(--accent-2-text);
    font-weight: 600;
  }

  .criterion.owned {
    color: var(--text);
  }
</style>
