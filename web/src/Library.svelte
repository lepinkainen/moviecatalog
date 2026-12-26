<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import {
    FORMATS,
    formatRank,
    getSeries,
    getShow,
    listItems,
    posterURL,
    seasonsLabel,
    statusLabel,
    thumb,
    titleLine,
    type LibraryItem,
    type SeriesLoader,
    type ShowLoader,
    type Title,
  } from './api';
  import SeasonList from './SeasonList.svelte';
  import CriterionLink from './CriterionLink.svelte';
  import SeriesList from './SeriesList.svelte';
  import UpgradeWish from './UpgradeWish.svelte';

  /**
   * selected: the title id from the URL whose discs are shown in the side panel.
   * q: a search from the URL (#/library?q=…), so a browser keyword search can open it.
   * load, loadSeries, loadShow: where the items, series and seasons come from; the static export passes its data.
   * readonly: the static export, with no catalogue to link to and nothing to refresh.
   */
  let {
    selected,
    q,
    load = listItems,
    loadSeries = getSeries,
    loadShow = getShow,
    readonly = false,
  }: {
    selected: number | null;
    q: string | null;
    load?: () => Promise<LibraryItem[]>;
    loadSeries?: SeriesLoader;
    loadShow?: ShowLoader;
    readonly?: boolean;
  } = $props();

  const uid = $props.id();
  const headingId = `${uid}-title`;

  // One card per movie or series, however many discs it is on.
  interface Entry {
    key: string;
    /** Every title id in the group; hand-typed titles get a new id per item. */
    ids: number[];
    title: Title;
    /** The series name for a movie in one, so a series files together: Raiders under I. */
    sortTitle: string;
    best: string | null;
    items: LibraryItem[];
    /** None of its discs has been confirmed yet, so the match is still a guess. */
    unconfirmed: boolean;
    addedAt: string;
    /** For a series: the seasons on its discs. */
    seasons: number[];
  }

  const FORMAT_FILTERS = ['all', ...[...FORMATS].reverse()] as const;
  type FormatFilter = (typeof FORMAT_FILTERS)[number];
  const KINDS = [
    { key: 'all', label: 'All' },
    { key: 'movie', label: 'Movies' },
    { key: 'tv', label: 'Series' },
  ] as const;
  type Kind = (typeof KINDS)[number]['key'];
  type Sort = 'title' | 'year' | 'added';

  const REFRESH_MS = 4000;
  /** Posters loaded at once, about the first screen; the rest wait until scrolled to. */
  const EAGER_POSTERS = 12;

  let items = $state<LibraryItem[] | null>(null);
  let error = $state<string | null>(null);
  let query = $state('');
  let format = $state<FormatFilter>('all');
  let kind = $state<Kind>('all');
  /** Only titles with a Criterion edition; with the DVD filter, the upgrade list. */
  let criterionOnly = $state(false);
  let sort = $state<Sort>('title');
  let searchInput = $state<HTMLInputElement>();
  let panel = $state<HTMLElement>();
  let heading = $state<HTMLHeadingElement>();

  // Below this width the panel covers the grid (the media queries in the
  // styles), so it is a modal dialog there and a plain aside beside the grid above.
  const overlayQuery = matchMedia('(max-width: 59.99rem)');
  let overlay = $state(overlayQuery.matches);

  function groupKey(t: Title): string {
    if (t.tmdb_id) return `${t.media_type}:${t.tmdb_id}`;
    return `text:${t.media_type}:${t.title.trim().toLowerCase()}:${t.year ?? ''}`;
  }

  // Words a shop listing adds around the title ("Alien (1979) [4K UHD + Blu-ray] Steelbook").
  const LISTING_WORDS = new Set([
    'blu', 'ray', 'bluray', 'dvd', 'uhd', '4k', 'hd', 'ultra', '2d', '3d', 'steelbook', 'edition',
    'collectors', 'limited', 'special', 'import', 'region', 'free', 'disc', 'discs', 'boxset', 'box', 'set',
  ]);

  // Lower case, no accents, punctuation as spaces: "Amélie!" → "amelie".
  function normalize(s: string): string {
    return s
      .normalize('NFD')
      .replace(/\p{M}/gu, '')
      .toLowerCase()
      .replace(/[^\p{L}\p{N}]+/gu, ' ')
      .trim();
  }

  function searchTerms(raw: string): string[] {
    const words = normalize(raw).split(' ').filter(Boolean);
    const kept = words.filter((w) => !LISTING_WORDS.has(w));
    // A search made only of such words ("Blu-ray") is still a search for them.
    return kept.length > 0 ? kept : words;
  }

  // Every term must appear in the title, original title or series name. A
  // year-like term also matches the release year give or take one, since
  // listings disagree.
  function matches(t: Title, terms: string[]): boolean {
    const text = ` ${normalize(t.title)} ${normalize(t.original_title ?? '')} ${normalize(t.series?.name ?? '')} `;
    // "spiderman" should find "Spider-Man".
    const compact = text.replaceAll(' ', '');
    return terms.every((term) => {
      if (text.includes(` ${term}`) || compact.includes(term)) return true;
      const year = /^(19|20)\d\d$/.test(term) ? Number(term) : null;
      return year !== null && t.year !== null && Math.abs(t.year - year) <= 1;
    });
  }

  // "The Thing" files under T, as on a shelf.
  function sortTitle(title: string): string {
    return title.replace(/^(the|a|an)\s+/i, '');
  }

  const entries = $derived.by(() => {
    const byKey = new Map<string, Entry>();
    for (const item of items ?? []) {
      if (item.status === 'captured') continue;
      for (const t of item.titles) {
        const k = groupKey(t);
        let e = byKey.get(k);
        if (!e) {
          e = {
            key: k,
            ids: [],
            title: t,
            sortTitle: sortTitle(t.series?.name ?? t.title),
            best: null,
            items: [],
            unconfirmed: true,
            addedAt: item.captured_at,
            seasons: [],
          };
          byKey.set(k, e);
        }
        if (!e.ids.includes(t.id)) e.ids.push(t.id);
        if (e.items.includes(item)) continue;
        e.seasons.push(...(t.seasons ?? []));
        e.items.push(item);
        if (formatRank(item.format) > formatRank(e.best)) e.best = item.format;
        if (item.status === 'identified') e.unconfirmed = false;
        if (item.captured_at > e.addedAt) e.addedAt = item.captured_at;
      }
    }
    for (const e of byKey.values()) e.items.sort((a, b) => formatRank(b.format) - formatRank(a.format));
    return [...byKey.values()];
  });

  const notInLibrary = $derived((items ?? []).filter((i) => i.status === 'captured' || i.titles.length === 0).length);

  /** A disc on the shelf is a Criterion edition. */
  const ownsCriterion = (e: Entry) => e.items.some((i) => i.criterion_edition);
  const hasCriterion = (e: Entry) => e.title.criterion.length > 0 || ownsCriterion(e);
  const criterionCount = $derived(
    entries.filter((e) => (kind === 'all' || e.title.media_type === kind) && hasCriterion(e)).length,
  );
  const kindMatches = $derived(
    entries.filter((e) => (kind === 'all' || e.title.media_type === kind) && (!criterionOnly || hasCriterion(e))),
  );

  const formatCounts = $derived.by(() => {
    const c: Record<string, number> = { all: kindMatches.length };
    for (const e of kindMatches) if (e.best) c[e.best] = (c[e.best] ?? 0) + 1;
    return c;
  });

  const visible = $derived.by(() => {
    const list = kindMatches.filter((e) => {
      if (format !== 'all' && e.best !== format) return false;
      return terms.length === 0 || matches(e.title, terms);
    });
    const compare = (a: string, b: string) => a.localeCompare(b, undefined, { sensitivity: 'base' });
    // A series in release order, then by name.
    const byTitle = (a: Entry, b: Entry) =>
      compare(a.sortTitle, b.sortTitle) ||
      (a.title.series && b.title.series ? (a.title.year ?? 9999) - (b.title.year ?? 9999) : 0) ||
      compare(a.title.title, b.title.title);
    switch (sort) {
      case 'title':
        return list.sort(byTitle);
      case 'year':
        return list.sort((a, b) => (b.title.year ?? 0) - (a.title.year ?? 0) || byTitle(a, b));
      case 'added':
        return list.sort((a, b) => b.addedAt.localeCompare(a.addedAt) || byTitle(a, b));
    }
  });

  const terms = $derived(searchTerms(query));

  // A search that comes in through the URL replaces the current one. Typing
  // keeps the URL in step without adding history entries.
  $effect(() => {
    if (q !== null) query = q;
  });

  function onsearch() {
    const hash = query.trim() ? `#/library?q=${encodeURIComponent(query.trim())}` : '#/library';
    history.replaceState(history.state, '', hash);
  }

  const current = $derived(selected === null ? null : (entries.find((e) => e.ids.includes(selected)) ?? null));

  async function refresh() {
    try {
      items = await load();
      error = null;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    }
  }

  onMount(() => {
    refresh();
    // The common visit is "do I own this?", so be ready to type. Skipped on
    // touch screens, where it would pop up the keyboard, and when the URL
    // opens a title, whose panel takes the focus.
    if (selected === null && matchMedia('(pointer: fine)').matches) searchInput?.focus();
    const onresize = () => (overlay = overlayQuery.matches);
    overlayQuery.addEventListener('change', onresize);
    const timer = readonly
      ? undefined
      : setInterval(() => {
          if (error || items?.some((i) => i.status === 'captured')) refresh();
        }, REFRESH_MS);
    return () => {
      overlayQuery.removeEventListener('change', onresize);
      clearInterval(timer);
    };
  });

  // Focus follows the panel: to its heading when a title is selected, and back
  // to that title's card when it closes. `current` is read untracked, because
  // every refresh replaces it and would pull the focus back to the heading.
  let opened: number | null = null;
  $effect(() => {
    const target = heading ?? panel;
    if (selected !== null) {
      opened = selected;
      if (!target) return;
      if (panel) panel.scrollTop = 0;
      target.focus({ preventScroll: true });
    } else if (opened !== null) {
      const was = opened;
      opened = null;
      const key = untrack(() => entries.find((e) => e.ids.includes(was))?.key);
      if (key) document.querySelector<HTMLElement>(`a[data-key="${CSS.escape(key)}"]`)?.focus();
    }
  });

  function close() {
    location.hash = '#/library';
  }

  function onkeydown(event: KeyboardEvent) {
    const target = event.target as HTMLElement;
    const typing = target.matches('input, textarea, select');
    if (event.key === '/' && !typing) {
      event.preventDefault();
      searchInput?.focus();
    } else if (event.key === 'Escape') {
      if (typing) target.blur();
      else if (selected !== null) close();
    }
  }

  // The seasons of the entry's series on one disc.
  function discSeasons(item: LibraryItem, entry: Entry): string | null {
    const t = item.titles.find((t) => groupKey(t) === entry.key);
    return t ? seasonsLabel(t.seasons ?? []) : null;
  }

  // The series name, unless the title already says it ("Indiana Jones and the Temple of Doom").
  function seriesLabel(t: Title): string | null {
    if (!t.series) return null;
    return ` ${normalize(t.title)} `.includes(` ${normalize(t.series.name)} `) ? null : t.series.name;
  }

  function tmdbURL(t: Title): string | null {
    return t.tmdb_id ? `https://www.themoviedb.org/${t.media_type}/${t.tmdb_id}` : null;
  }
</script>

<svelte:window {onkeydown} />

<div class="layout" class:open={selected !== null}>
  <main inert={overlay && selected !== null}>
    {#if !readonly}<h1 class="visually-hidden">Library</h1>{/if}
    <search class="controls">
      <input
        type="search"
        placeholder="Do I own…?  Type or paste a title  ( / )"
        aria-label="Search titles"
        bind:value={query}
        oninput={onsearch}
        bind:this={searchInput}
      />
      <div class="group" role="group" aria-label="Best format">
        {#each FORMAT_FILTERS as f (f)}
          <button aria-pressed={format === f} onclick={() => (format = f)}>
            {f === 'all' ? 'All' : f} <span class="n">{formatCounts[f] ?? 0}</span>
          </button>
        {/each}
      </div>
      <div class="group" role="group" aria-label="Kind">
        {#each KINDS as k (k.key)}
          <button aria-pressed={kind === k.key} onclick={() => (kind = k.key)}>{k.label}</button>
        {/each}
      </div>
      {#if criterionCount > 0 || criterionOnly}
        <div class="group">
          <button
            aria-pressed={criterionOnly}
            title="Only titles with a Criterion Collection edition"
            onclick={() => (criterionOnly = !criterionOnly)}
          >
            Criterion <span class="n">{criterionCount}</span>
          </button>
        </div>
      {/if}
      <label class="sort">
        Sort
        <select bind:value={sort}>
          <option value="title">Title</option>
          <option value="year">Year</option>
          <option value="added">Recently added</option>
        </select>
      </label>
    </search>

    {#if error}
      <p class="error" role="alert">Could not load the library: {error}</p>
    {/if}

    {#if items === null}
      {#if !error}<p class="empty">Loading…</p>{/if}
    {:else if entries.length === 0}
      <p class="empty">No identified titles yet.{#if !readonly} <a href="#/items">See the catalogue.</a>{/if}</p>
    {:else if visible.length === 0}
      {#if terms.length > 0}
        <div class="verdict" role="status">
          <strong>Not in your collection</strong>
          <span class="muted">
            Nothing matches “{query.trim()}”{format !== 'all' || kind !== 'all' || criterionOnly
              ? ' with the current filters'
              : ''}.
          </span>
        </div>
      {:else}
        <p class="empty">No titles match.</p>
      {/if}
    {:else}
      <ul class="grid">
        {#each visible as entry, i (entry.key)}
          {@const poster = posterURL(entry.title.poster_path, 342)}
          <li>
            <a
              href="#/library/{entry.ids[0]}"
              class="card"
              class:selected={current === entry}
              data-key={entry.key}
              aria-current={current === entry ? 'true' : undefined}
            >
              <span class="poster">
                {#if poster}
                  <!-- The first rows are in view on load, and the very first is the largest paint. -->
                  <img
                    loading={i < EAGER_POSTERS ? undefined : 'lazy'}
                    fetchpriority={i === 0 ? 'high' : undefined}
                    src={poster}
                    alt=""
                  />
                {:else}
                  <span class="noposter">{entry.title.title}</span>
                {/if}
                {#if entry.best}
                  <span class="badge f-{formatRank(entry.best)}">{entry.best}</span>
                {/if}
                {#if entry.items.length > 1}
                  <span class="copies" title="{entry.items.length} discs">
                    <span aria-hidden="true">×{entry.items.length}</span>
                    <span class="visually-hidden">{entry.items.length} discs</span>
                  </span>
                {/if}
              </span>
              <span class="name">{entry.title.title}</span>
              {#if seriesLabel(entry.title)}<span class="series">{seriesLabel(entry.title)}</span>{/if}
              <span class="meta">
                {entry.title.year ?? '—'}
                {#if entry.title.media_type === 'tv'}· {seasonsLabel(entry.seasons) ?? 'series'}{/if}
                {#if hasCriterion(entry)}<span
                    class="criterion"
                    class:upgrade={entry.best === 'DVD' && !ownsCriterion(entry)}
                    title={ownsCriterion(entry)
                      ? 'You own the Criterion Collection edition'
                      : 'There is a Criterion Collection edition'}
                    >· {ownsCriterion(entry) ? 'Own Criterion' : 'Criterion'}</span
                  >{/if}
                {#if entry.unconfirmed}<span class="review">· in review</span>{/if}
              </span>
            </a>
          </li>
        {/each}
      </ul>
    {/if}

    {#if notInLibrary > 0 && !readonly}
      <p class="empty small">
        {notInLibrary} disc{notInLibrary === 1 ? ' is' : 's are'} not shown because {notInLibrary === 1
          ? 'it is'
          : 'they are'} still waiting or unidentified. <a href="#/items">Open the catalogue.</a>
      </p>
    {/if}
  </main>

  {#if selected !== null}
    <!-- For the pointer only; the ✕ is the close button for the keyboard and screen readers. -->
    <button class="backdrop" tabindex="-1" aria-hidden="true" onclick={close}></button>
    <aside
      bind:this={panel}
      tabindex="-1"
      role={overlay ? 'dialog' : undefined}
      aria-modal={overlay ? 'true' : undefined}
      aria-labelledby={overlay && current ? headingId : undefined}
      aria-label={overlay && current ? undefined : 'Title details'}
    >
      <button class="close" aria-label="Close" onclick={close}>✕</button>
      {#if current}
        {@const t = current.title}
        {@const poster = posterURL(t.poster_path, 342)}
        {@const tmdb = tmdbURL(t)}
        {#if poster}<img class="big" src={poster} alt="{t.title} poster" />{/if}
        <h2 id={headingId} tabindex="-1" bind:this={heading}>{t.title}{#if t.year}&nbsp;<span class="muted">({t.year})</span>{/if}</h2>
        {#if t.original_title && t.original_title !== t.title}
          <p class="muted">{t.original_title}</p>
        {/if}
        <p class="muted">
          {t.media_type === 'tv' ? 'Series' : 'Movie'}
          {#if tmdb}· <a href={tmdb} target="_blank" rel="noopener">TMDB</a>{:else}· no TMDB match{/if}
          {#if hasCriterion(current)}
            · <CriterionLink editions={t.criterion} owned={ownsCriterion(current)} upgrade={current.best === 'DVD'} />
          {/if}
        </p>
        <p>
          Best owned: <strong>{current.best ?? 'unknown format'}</strong>
          <!-- A movie in a series gets its upgrade button in the series list. -->
          {#if current.best === 'DVD' && t.media_type === 'movie' && !t.series && !readonly}
            <UpgradeWish title={t} />
          {/if}
          {#if current.unconfirmed}<span class="review">· still in review</span>{/if}
        </p>

        {#if t.series}
          <SeriesList id={t.series.id} current={t.tmdb_id ? [t.tmdb_id] : []} load={loadSeries} {readonly} />
        {/if}
        {#if t.media_type === 'tv' && t.tmdb_id}
          <SeasonList id={t.tmdb_id} load={loadShow} {readonly} />
        {/if}

        <h3>On {current.items.length} disc{current.items.length === 1 ? '' : 's'}</h3>
        <ul class="discs">
          {#each current.items as item (item.id)}
            {@const front = item.images?.find((i) => i.kind === 'front')}
            <li>
              {#if readonly}
                <div class="disc">
                  <span class="text">
                    <strong>{item.format ?? 'Unknown format'}{item.criterion_edition ? ' · Criterion' : ''}</strong>
                    {#if item.titles.length > 1}<span class="muted">{titleLine(item)}</span>{/if}
                    {#if discSeasons(item, current)}<span class="muted">{discSeasons(item, current)}</span>{/if}
                  </span>
                </div>
              {:else}
                <a class="disc" href="#/items/{item.id}">
                  {#if front}<img src={thumb(front, 160)} alt="" loading="lazy" />{:else}<span class="noimg"></span>{/if}
                  <span class="text">
                    <span
                      ><strong>{item.format ?? 'Unknown format'}{item.criterion_edition ? ' · Criterion' : ''}</strong>
                      <span class="muted">#{item.id}</span></span
                    >
                    {#if item.titles.length > 1}<span class="muted">{titleLine(item)}</span>{/if}
                    {#if discSeasons(item, current)}<span class="muted">{discSeasons(item, current)}</span>{/if}
                    {#if item.notes}<span class="muted">{item.notes}</span>{/if}
                    {#if item.status !== 'identified'}<span class="review">{statusLabel(item.status)}</span>{/if}
                  </span>
                </a>
              {/if}
            </li>
          {/each}
        </ul>
      {:else if items !== null}
        <p class="muted">This title is no longer in the library.</p>
      {/if}
    </aside>
  {/if}
</div>

<style>
  .layout {
    max-width: 100rem;
    margin: 0 auto;
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 1rem;
    padding: 1rem;
  }

  main {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    min-width: 0;
  }

  .controls {
    display: flex;
    flex-wrap: wrap;
    gap: 0.75rem;
    align-items: center;
  }

  input,
  select {
    font: inherit;
    color: var(--text);
    background: var(--surface);
    border: 1px solid var(--control-border);
    border-radius: 0.5rem;
    padding: 0.5rem 0.75rem;
  }

  input {
    flex: 1 1 16rem;
  }

  .group {
    display: flex;
    gap: 0.25rem;
  }

  .group button {
    font: inherit;
    color: var(--muted);
    background: none;
    border: 1px solid transparent;
    border-radius: 0.5rem;
    padding: 0.45rem 0.7rem;
    cursor: pointer;
  }

  .group button[aria-pressed='true'] {
    color: var(--text);
    background: var(--surface);
    border-color: var(--control-border);
  }

  .n {
    font-variant-numeric: tabular-nums;
    opacity: 0.7;
  }

  .sort {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    color: var(--muted);
  }

  .grid {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(9.5rem, 1fr));
    gap: 1.25rem 1rem;
  }

  .card {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    color: inherit;
    text-decoration: none;
    border-radius: 0.6rem;
  }

  .poster {
    position: relative;
    display: block;
    aspect-ratio: 2 / 3;
    border-radius: 0.6rem;
    overflow: hidden;
    background: var(--surface);
    margin-bottom: 0.3rem;
    transition: transform 120ms ease;
  }

  .card:hover .poster,
  .card:focus-visible .poster {
    transform: translateY(-2px);
  }

  .card.selected .poster {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }

  .poster img {
    display: block;
    width: 100%;
    height: 100%;
    object-fit: cover;
  }

  .noposter {
    display: flex;
    align-items: center;
    justify-content: center;
    height: 100%;
    padding: 0.75rem;
    text-align: center;
    color: var(--muted);
    font-weight: 600;
    border: 1px dashed var(--border);
    border-radius: 0.6rem;
    overflow-wrap: anywhere;
  }

  .badge,
  .copies {
    position: absolute;
    top: 0.4rem;
    font-size: 0.75rem;
    font-weight: 700;
    padding: 0.1rem 0.4rem;
    border-radius: 0.3rem;
    box-shadow: 0 1px 3px rgb(0 0 0 / 0.35);
  }

  .badge {
    left: 0.4rem;
  }

  .copies {
    right: 0.4rem;
    background: rgb(0 0 0 / 0.7);
    color: #fff;
  }

  /* Ranks from formatRank: 0 DVD, 1 Blu-ray, 2 UHD. */
  .f-0 {
    background: var(--surface);
    color: var(--text);
  }
  .f-1 {
    background: var(--accent);
    color: var(--on-accent);
  }
  .f-2 {
    background: var(--text);
    color: var(--bg);
  }

  .name {
    font-weight: 600;
    line-height: 1.25;
    overflow-wrap: anywhere;
  }

  .meta,
  .series {
    font-size: 0.85rem;
    color: var(--muted);
  }

  .series {
    overflow-wrap: anywhere;
  }

  /* Owned only on DVD with a Criterion edition out: the upgrade worth making. */
  .criterion.upgrade {
    color: var(--accent-2-text);
    font-weight: 600;
  }

  .review,
  .error {
    color: var(--danger);
  }

  .muted {
    color: var(--muted);
    font-weight: 400;
  }

  .empty {
    color: var(--muted);
    text-align: center;
    padding: 2rem 0;
  }

  .verdict {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.25rem;
    padding: 2rem 1rem;
    background: var(--surface);
    border-radius: 0.75rem;
    text-align: center;
  }

  .verdict strong {
    font-size: 1.3rem;
  }

  .empty.small {
    padding: 0.5rem 0;
    font-size: 0.9rem;
  }

  a {
    color: var(--link);
  }

  aside {
    position: relative;
    background: var(--surface);
    border-radius: 0.75rem;
    padding: 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }

  /* Focused from script only, to give keyboard and screen reader users a
     starting point in the panel; neither is a control, so no ring. */
  aside:focus,
  aside h2:focus {
    outline: none;
  }

  aside h2 {
    margin: 0;
    font-size: 1.3rem;
    padding-right: 2rem;
    overflow-wrap: anywhere;
  }

  aside h3 {
    margin: 0.75rem 0 0;
    font-size: 1rem;
  }

  aside p {
    margin: 0;
  }

  .big {
    width: 60%;
    aspect-ratio: 2 / 3;
    object-fit: cover;
    align-self: center;
    border-radius: 0.5rem;
    margin-bottom: 0.5rem;
  }

  .close {
    position: absolute;
    top: 0.6rem;
    right: 0.6rem;
    font: inherit;
    color: var(--muted);
    background: none;
    border: none;
    padding: 0.3rem 0.5rem;
    cursor: pointer;
    border-radius: 0.4rem;
  }

  .close:hover {
    background: var(--bg);
  }

  .discs {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }

  .disc {
    display: flex;
    gap: 0.75rem;
    align-items: center;
    padding: 0.4rem;
    border-radius: 0.5rem;
    color: inherit;
    text-decoration: none;
    background: var(--bg);
  }

  a.disc:hover {
    outline: 1px solid var(--border);
  }

  .discs img,
  .noimg {
    width: 3rem;
    height: 4rem;
    object-fit: cover;
    border-radius: 0.3rem;
    background: var(--surface);
    flex: none;
  }

  .text {
    display: flex;
    flex-direction: column;
    min-width: 0;
    font-size: 0.9rem;
    overflow-wrap: anywhere;
  }

  .backdrop {
    display: none;
  }

  /* Wide screens: the panel sits beside the grid. */
  @media (min-width: 60rem) {
    .layout.open {
      grid-template-columns: minmax(0, 1fr) 24rem;
    }

    aside {
      position: sticky;
      top: 1rem;
      align-self: start;
      max-height: calc(100dvh - 2rem);
      overflow: auto;
    }
  }

  /* Narrow screens: the panel slides over the grid. */
  @media (max-width: 59.99rem) {
    .backdrop {
      display: block;
      position: fixed;
      inset: 0;
      border: none;
      background: rgb(0 0 0 / 0.45);
      cursor: default;
    }

    aside {
      position: fixed;
      top: 0;
      right: 0;
      bottom: 0;
      width: min(26rem, 100%);
      border-radius: 0;
      overflow: auto;
      overscroll-behavior: contain;
    }
  }
</style>
