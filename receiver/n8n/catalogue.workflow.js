import { workflow, node, trigger, ifElse, newCredential, expr } from '@n8n/workflow-sdk';

// Acquired Taste - catalogue. Turns Playnite's copies into games: every copy in the newest export
// gets an IGDB game, and every game its description (genres, themes, modes, critics, similar
// games…). Runs after each export (called by "Acquired Taste - library export") and by hand.
// Incremental: a copy already matched is left alone, one that couldn't be matched is tried again
// after 30 days, a game's description is refreshed after 30 days.
//
// Three ways to match, in this order, most certain first:
// 1. store-id: IGDB knows the store's ID (Steam, GOG: ~95% of those copies);
// 2. library-name: same normalized title as a copy already matched by ID (the Epic copy of a game
//    also owned on Steam);
// 3. igdb-search: IGDB's search, taken only when a result's normalized title is identical. Anything
//    less certain stays unmatched, with the candidates kept for a look by hand.
//
// Each stage starts from a query that always returns one row, so a stage with nothing to do hands
// over to the next instead of stopping the run.

const PG = { postgres: { id: 'NlBswhJMRxNpSzal', name: 'Acquired Taste - Postgres' } };
const IGDB_AUTH = { oAuth2Api: newCredential('IGDB (Twitch app)') };

// Same rules as normalize_title() in catalogue.sql: keep them in step.
const NORMALIZE = `
function norm(t) {
  let s = (t || '').toLowerCase();
  s = s.replace(/&/g, ' and ');
  s = s.replace(/\\s*-\\s*ce$/, '');
  s = s.replace(/\\s*[-:–—]\\s*[^-:–—]*edition$/, '');
  s = s.replace(/\\s+((game of the year|goty|definitive|complete|deluxe|ultimate|gold|special|enhanced|standard|premium|anniversary|remastered|maximum|collector's|collectors|[0-9]{4})\\s+)+edition$/, '');
  const ROMAN = { ii: '2', iii: '3', iv: '4', v: '5', vi: '6', vii: '7', viii: '8' };
  s = s.replace(/(^|[^a-z0-9])(viii|vii|vi|iv|v|iii|ii)(?=$|[^a-z0-9])/g, (m, pre, r) => pre + ROMAN[r]);
  return s.replace(/[^a-z0-9]+/g, '');
}`;

const SAVE_COPIES = `with saved as (
  insert into copies (copy_id, source, store_id, name, igdb_id, method, confidence, candidates, tried_at)
  select x.copy_id, x.source, x.store_id, x.name, x.igdb_id, x.method, x.confidence, x.candidates, now()
  from jsonb_to_recordset($1::jsonb) as x(copy_id uuid, source text, store_id text, name text, igdb_id bigint, method text, confidence real, candidates jsonb)
  on conflict (copy_id) do update
    set igdb_id = excluded.igdb_id, method = excluded.method, confidence = excluded.confidence,
        candidates = excluded.candidates, name = excluded.name, tried_at = now()
    where copies.method is distinct from 'manual'
  returning 1)
select count(*) as saved from saved`;

// --- Triggers ---------------------------------------------------------------------------------

const byHand = trigger({
  type: 'n8n-nodes-base.manualTrigger',
  version: 1,
  config: { name: 'Run by hand' },
});

const afterExport = trigger({
  type: 'n8n-nodes-base.executeWorkflowTrigger',
  version: 1.3,
  config: { name: 'After an export', parameters: { inputSource: 'passthrough' } },
});

// IGDB wants the app's Client ID as a header on every call, besides the token. Not a secret (it
// identifies the app), so it lives here; the secret lives in the OAuth2 credential.
const config = node({
  type: 'n8n-nodes-base.set',
  version: 3.4,
  config: {
    name: 'Config',
    executeOnce: true,
    parameters: {
      mode: 'manual',
      includeOtherFields: false,
      assignments: {
        assignments: [
          { id: 'igdb-client-id', name: 'igdbClientId', value: '', type: 'string' },
        ],
      },
    },
  },
});

// --- 1. By store ID ---------------------------------------------------------------------------

const byIdTodo = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Copies to match by store ID',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: `with todo as (
  select l.copy_id, l.source, l.store_id, l.name
  from latest_copies l left join copies c using (copy_id)
  where l.store_id is not null
    and l.source in ('Steam', 'Steam Family Sharing', 'GOG')
    and (c.copy_id is null or (c.igdb_id is null and c.tried_at < now() - interval '30 days')))
select coalesce((select json_agg(todo) from todo), '[]'::json) as copies`,
    },
    credentials: PG,
  },
});

const byIdQueries = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Store ID queries',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `// IGDB's external_game_source IDs.
const SOURCES = { 'Steam': 1, 'Steam Family Sharing': 1, 'GOG': 5 };
const copies = $input.first().json.copies || [];
const bySource = {};
for (const c of copies) (bySource[SOURCES[c.source]] ||= new Set()).add(c.store_id);
const out = [];
for (const [source, ids] of Object.entries(bySource)) {
  const list = [...ids];
  for (let i = 0; i < list.length; i += 400) {
    const uids = list.slice(i, i + 400).map(u => JSON.stringify(u)).join(',');
    out.push({ json: { endpoint: 'external_games', body: \`fields uid,game,external_game_source; where external_game_source = \${source} & uid = (\${uids}); limit 500;\` } });
  }
}
return out.length ? out : [{ json: { noop: true } }];`,
    },
  },
});

const anyById = ifElse({
  version: 2.2,
  config: {
    name: 'Anything to look up by ID?',
    parameters: {
      conditions: {
        options: { caseSensitive: true, leftValue: '', typeValidation: 'loose' },
        conditions: [{ leftValue: expr('{{ $json.noop }}'), operator: { type: 'boolean', operation: 'notTrue', singleValue: true } }],
        combinator: 'and',
      },
    },
  },
});

const igdbById = node({
  type: 'n8n-nodes-base.httpRequest',
  version: 4.5,
  config: {
    name: 'IGDB by store ID',
    parameters: {
      method: 'POST',
      url: expr('https://api.igdb.com/v4/{{ $json.endpoint }}'),
      authentication: 'genericCredentialType',
      genericAuthType: 'oAuth2Api',
      sendHeaders: true,
      headerParameters: { parameters: [{ name: 'Client-ID', value: expr("{{ $('Config').first().json.igdbClientId }}") }] },
      sendBody: true,
      contentType: 'raw',
      rawContentType: 'text/plain',
      body: expr('{{ $json.body }}'),
      // One item per request, even when IGDB answers []: the next step must always run.
      options: {
        batching: { batch: { batchSize: 4, batchInterval: 1100 } },
        response: { response: { fullResponse: true } },
      },
    },
    credentials: IGDB_AUTH,
  },
});

const byIdRows = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Store ID matches',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `const SOURCES = { 'Steam': 1, 'Steam Family Sharing': 1, 'GOG': 5 };
const found = new Map();
for (const item of $input.all()) {
  for (const r of item.json.body || []) found.set(r.external_game_source + ':' + r.uid, r.game);
}
const copies = $('Copies to match by store ID').first().json.copies || [];
const rows = copies
  .filter(c => found.has(SOURCES[c.source] + ':' + c.store_id))
  .map(c => ({ copy_id: c.copy_id, source: c.source, store_id: c.store_id, name: c.name,
               igdb_id: found.get(SOURCES[c.source] + ':' + c.store_id), method: 'store-id', confidence: 1, candidates: null }));
return [{ json: { rows } }];`,
    },
  },
});

const saveById = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Save store ID matches',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: SAVE_COPIES,
      options: { queryReplacement: expr('{{ [ JSON.stringify($json.rows) ] }}') },
    },
    credentials: PG,
  },
});

// --- 2. By title already in the library, then 3. by IGDB search --------------------------------

const byTitle = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Match by title in library',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: `with known as (
  select distinct on (l.norm_name) l.norm_name, c.igdb_id
  from latest_copies l join copies c using (copy_id)
  where c.igdb_id is not null and c.method in ('store-id', 'manual') and l.norm_name <> ''
  order by l.norm_name, c.method desc),
open as (
  select l.* from latest_copies l left join copies c using (copy_id)
  where l.norm_name <> ''
    and (c.copy_id is null or (c.igdb_id is null and c.tried_at < now() - interval '30 days'))),
saved as (
  insert into copies (copy_id, source, store_id, name, igdb_id, method, confidence)
  select o.copy_id, o.source, o.store_id, o.name, k.igdb_id, 'library-name', 0.9
  from open o join known k using (norm_name)
  on conflict (copy_id) do update
    set igdb_id = excluded.igdb_id, method = excluded.method, confidence = excluded.confidence, candidates = null, tried_at = now()
  returning copy_id),
todo as (
  select o.copy_id, o.source, o.store_id, o.name, o.norm_name from open o
  where o.copy_id not in (select copy_id from saved))
select (select count(*) from saved) as by_title,
       coalesce((select json_agg(todo) from todo), '[]'::json) as copies`,
    },
    credentials: PG,
  },
});

const searchQueries = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Search queries',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `// One search per title, not per copy: five copies of a game cost one request.
const copies = $input.first().json.copies || [];
const titles = new Map();
for (const c of copies) if (!titles.has(c.norm_name)) titles.set(c.norm_name, c.name);
const out = [...titles].map(([norm, name]) => {
  const q = name.replace(/[™®©"\\\\]/g, ' ').replace(/\\s+/g, ' ').trim();
  return { json: { norm, body: \`search "\${q}"; fields id,name,game_type.type,version_parent,parent_game,first_release_date; where platforms = (3,6,13,14); limit 10;\` } };
});
return out.length ? out : [{ json: { noop: true } }];`,
    },
  },
});

const anySearch = ifElse({
  version: 2.2,
  config: {
    name: 'Anything to search?',
    parameters: {
      conditions: {
        options: { caseSensitive: true, leftValue: '', typeValidation: 'loose' },
        conditions: [{ leftValue: expr('{{ $json.noop }}'), operator: { type: 'boolean', operation: 'notTrue', singleValue: true } }],
        combinator: 'and',
      },
    },
  },
});

const igdbSearch = node({
  type: 'n8n-nodes-base.httpRequest',
  version: 4.5,
  config: {
    name: 'IGDB search',
    parameters: {
      method: 'POST',
      url: 'https://api.igdb.com/v4/games',
      authentication: 'genericCredentialType',
      genericAuthType: 'oAuth2Api',
      sendHeaders: true,
      headerParameters: { parameters: [{ name: 'Client-ID', value: expr("{{ $('Config').first().json.igdbClientId }}") }] },
      sendBody: true,
      contentType: 'raw',
      rawContentType: 'text/plain',
      body: expr('{{ $json.body }}'),
      options: {
        batching: { batch: { batchSize: 4, batchInterval: 1100 } },
        response: { response: { fullResponse: true } },
      },
    },
    credentials: IGDB_AUTH,
  },
});

const searchRows = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Pick search results',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `${NORMALIZE}
// Prefer the game itself over its bundles, DLC and ports; then the original over a later version.
const RANK = { 'Main Game': 0, 'Remake': 1, 'Remaster': 1, 'Expanded Game': 2, 'Standalone Expansion': 2, 'Port': 3 };
const picked = new Map();
$input.all().forEach((item, i) => {
  const target = $('Search queries').itemMatching(i).json.norm;
  const results = item.json.body || [];
  const exact = results
    .filter(r => norm(r.name) === target)
    .sort((a, b) => (RANK[a.game_type?.type] ?? 9) - (RANK[b.game_type?.type] ?? 9)
                  || (a.version_parent ? 1 : 0) - (b.version_parent ? 1 : 0)
                  || (a.first_release_date ?? 9e12) - (b.first_release_date ?? 9e12));
  picked.set(target, exact.length
    ? { igdb_id: exact[0].id, candidates: null }
    : { igdb_id: null, candidates: results.slice(0, 5).map(r => ({ id: r.id, name: r.name, type: r.game_type?.type ?? null })) });
});
const copies = $('Match by title in library').first().json.copies || [];
const rows = copies.filter(c => picked.has(c.norm_name)).map(c => {
  const p = picked.get(c.norm_name);
  return { copy_id: c.copy_id, source: c.source, store_id: c.store_id, name: c.name, igdb_id: p.igdb_id,
           method: p.igdb_id ? 'igdb-search' : 'unmatched', confidence: p.igdb_id ? 0.8 : null, candidates: p.candidates };
});
return [{ json: { rows } }];`,
    },
  },
});

const saveSearch = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Save search matches',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: SAVE_COPIES,
      options: { queryReplacement: expr('{{ [ JSON.stringify($json.rows) ] }}') },
    },
    credentials: PG,
  },
});

// --- 4. Describe the games --------------------------------------------------------------------

const toDescribe = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Games to describe',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: `select coalesce(json_agg(distinct c.igdb_id), '[]'::json) as ids
from copies c left join games g on g.igdb_id = c.igdb_id
where c.igdb_id is not null and (g.igdb_id is null or g.fetched_at < now() - interval '30 days')`,
    },
    credentials: PG,
  },
});

const describeQueries = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Description queries',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `const FIELDS = 'name,slug,url,game_type.type,parent_game,version_parent,first_release_date,summary,genres.name,themes.name,game_modes.name,player_perspectives.name,keywords.name,franchises.name,collections.name,involved_companies.company.name,involved_companies.developer,involved_companies.publisher,similar_games,aggregated_rating,aggregated_rating_count,rating,rating_count,cover.image_id';
const ids = $input.first().json.ids || [];
const out = [];
for (let i = 0; i < ids.length; i += 500) {
  out.push({ json: { body: \`fields \${FIELDS}; where id = (\${ids.slice(i, i + 500).join(',')}); limit 500;\` } });
}
return out.length ? out : [{ json: { noop: true } }];`,
    },
  },
});

const anyDescribe = ifElse({
  version: 2.2,
  config: {
    name: 'Anything to describe?',
    parameters: {
      conditions: {
        options: { caseSensitive: true, leftValue: '', typeValidation: 'loose' },
        conditions: [{ leftValue: expr('{{ $json.noop }}'), operator: { type: 'boolean', operation: 'notTrue', singleValue: true } }],
        combinator: 'and',
      },
    },
  },
});

const igdbGames = node({
  type: 'n8n-nodes-base.httpRequest',
  version: 4.5,
  config: {
    name: 'IGDB games',
    parameters: {
      method: 'POST',
      url: 'https://api.igdb.com/v4/games',
      authentication: 'genericCredentialType',
      genericAuthType: 'oAuth2Api',
      sendHeaders: true,
      headerParameters: { parameters: [{ name: 'Client-ID', value: expr("{{ $('Config').first().json.igdbClientId }}") }] },
      sendBody: true,
      contentType: 'raw',
      rawContentType: 'text/plain',
      body: expr('{{ $json.body }}'),
      options: {
        batching: { batch: { batchSize: 4, batchInterval: 1100 } },
        response: { response: { fullResponse: true } },
      },
    },
    credentials: IGDB_AUTH,
  },
});

const gameRows = node({
  type: 'n8n-nodes-base.code',
  version: 2,
  config: {
    name: 'Shape games',
    parameters: {
      mode: 'runOnceForAllItems',
      jsCode: `const names = list => (list || []).map(x => x.name).filter(Boolean);
const companies = (g, role) => (g.involved_companies || []).filter(c => c[role]).map(c => c.company?.name).filter(Boolean);
const rows = [];
for (const item of $input.all()) {
  for (const g of item.json.body || []) {
    rows.push({
      igdb_id: g.id, name: g.name, slug: g.slug ?? null, url: g.url ?? null,
      game_type: g.game_type?.type ?? null, parent_game: g.parent_game ?? null, version_parent: g.version_parent ?? null,
      first_release_date: g.first_release_date ? new Date(g.first_release_date * 1000).toISOString().slice(0, 10) : null,
      summary: g.summary ?? null,
      genres: names(g.genres), themes: names(g.themes), game_modes: names(g.game_modes),
      player_perspectives: names(g.player_perspectives), keywords: names(g.keywords),
      franchises: names(g.franchises), collections: names(g.collections),
      developers: companies(g, 'developer'), publishers: companies(g, 'publisher'),
      similar_games: g.similar_games || [],
      aggregated_rating: g.aggregated_rating ?? null, aggregated_rating_count: g.aggregated_rating_count ?? null,
      rating: g.rating ?? null, rating_count: g.rating_count ?? null,
      cover_image_id: g.cover?.image_id ?? null,
    });
  }
}
return [{ json: { rows } }];`,
    },
  },
});

const saveGames = node({
  type: 'n8n-nodes-base.postgres',
  version: 2.9,
  config: {
    name: 'Save games',
    executeOnce: true,
    parameters: {
      operation: 'executeQuery',
      query: `with saved as (
  insert into games (igdb_id, name, slug, url, game_type, parent_game, version_parent, first_release_date, summary,
                     genres, themes, game_modes, player_perspectives, keywords, franchises, collections, developers, publishers,
                     similar_games, aggregated_rating, aggregated_rating_count, rating, rating_count, cover_image_id, fetched_at)
  select x.igdb_id, x.name, x.slug, x.url, x.game_type, x.parent_game, x.version_parent, x.first_release_date, x.summary,
         x.genres, x.themes, x.game_modes, x.player_perspectives, x.keywords, x.franchises, x.collections, x.developers, x.publishers,
         x.similar_games, x.aggregated_rating, x.aggregated_rating_count, x.rating, x.rating_count, x.cover_image_id, now()
  from jsonb_to_recordset($1::jsonb) as x(igdb_id bigint, name text, slug text, url text, game_type text, parent_game bigint,
       version_parent bigint, first_release_date date, summary text, genres text[], themes text[], game_modes text[],
       player_perspectives text[], keywords text[], franchises text[], collections text[], developers text[], publishers text[],
       similar_games bigint[], aggregated_rating real, aggregated_rating_count int, rating real, rating_count int, cover_image_id text)
  on conflict (igdb_id) do update set
    name = excluded.name, slug = excluded.slug, url = excluded.url, game_type = excluded.game_type,
    parent_game = excluded.parent_game, version_parent = excluded.version_parent, first_release_date = excluded.first_release_date,
    summary = excluded.summary, genres = excluded.genres, themes = excluded.themes, game_modes = excluded.game_modes,
    player_perspectives = excluded.player_perspectives, keywords = excluded.keywords, franchises = excluded.franchises,
    collections = excluded.collections, developers = excluded.developers, publishers = excluded.publishers,
    similar_games = excluded.similar_games, aggregated_rating = excluded.aggregated_rating,
    aggregated_rating_count = excluded.aggregated_rating_count, rating = excluded.rating, rating_count = excluded.rating_count,
    cover_image_id = excluded.cover_image_id, fetched_at = now()
  returning 1)
select count(*) as saved from saved`,
      options: { queryReplacement: expr('{{ [ JSON.stringify($json.rows) ] }}') },
    },
    credentials: PG,
  },
});

export default workflow('acquired-taste-catalogue', 'Acquired Taste - catalogue')
  .add(byHand)
  .to(config)
  .add(afterExport)
  .to(config)
  .to(byIdTodo)
  .to(byIdQueries)
  .to(anyById
    .onTrue(igdbById.to(byIdRows).to(saveById).to(byTitle))
    .onFalse(byTitle))
  .add(byTitle)
  .to(searchQueries)
  .to(anySearch
    .onTrue(igdbSearch.to(searchRows).to(saveSearch).to(toDescribe))
    .onFalse(toDescribe))
  .add(toDescribe)
  .to(describeQueries)
  .to(anyDescribe
    .onTrue(igdbGames.to(gameRows).to(saveGames)));
