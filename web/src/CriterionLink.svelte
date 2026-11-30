<script lang="ts">
  import type { CriterionEdition } from './api';

  /**
   * Links to a movie's Criterion Collection releases ("Criterion #2").
   * upgrade: the best copy owned is a DVD, so say it is worth replacing.
   */
  let { editions, upgrade = false }: { editions: CriterionEdition[]; upgrade?: boolean } = $props();
</script>

{#each editions as e (e.url)}
  <a
    class="criterion"
    class:upgrade
    href={e.url}
    target="_blank"
    rel="noopener"
    title={upgrade
      ? 'There is a Criterion Collection edition: worth the upgrade'
      : 'There is a Criterion Collection edition'}
    >{upgrade ? 'Upgrade: ' : ''}Criterion{#if e.spine !== null}&nbsp;#{e.spine}{/if}</a
  >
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

  .criterion:hover {
    color: var(--text);
  }

  .criterion.upgrade {
    color: var(--accent-2-text);
    font-weight: 600;
  }
</style>
