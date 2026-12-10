# Static Editorial Datasets (`frontend/src/data`)

## Overview
Provides pure, static frontend datasets and lookup helpers for curated landing-page article samples, Folo Discover source categories, and onboarding starter feed packs without runtime I/O or mutable state.

## Interface
- `[landingSamples.ts:LandingSample]` — TypeScript interface describing a curated landing-page sample article and summary breakdown.
- `[landingSamples.ts:landingSamples]` — Exported `LandingSample[]` array containing 3 curated landing samples (`effective-agents`, `do-things`, `monolith-first`).
- `[sourceDirectory.ts:SOURCE_CATEGORIES]` — Exported `as const` readonly tuple of 21 source directory category descriptors (`id`, `name`, `emoji`, `description`).
- `[starterPacks.ts:StarterFeed]` — TypeScript interface (`title`, `url`, `description`) for an individual starter RSS/Atom feed.
- `[starterPacks.ts:StarterPack]` — TypeScript interface (`id`, `title`, `tagline`, `description`, `audience`, `category`, `feeds`) for an onboarding starter pack.
- `[starterPacks.ts:starterPacks]` — Exported `StarterPack[]` array of 6 onboarding packs (`chinese`, `engineering`, `product`, `ai-deep`, `science-ideas`, `geek-life`), each listing 4 feeds (24 feeds total).
- `[starterPacks.ts:findStarterPack]` — `(slug: string | undefined) => StarterPack | undefined`, looks up a starter pack by exact `id`.
- `[starterPacks.ts:buildPacksOPML]` — `(packs: StarterPack[], title?: string) => string`, generates XML-escaped OPML 2.0 markup grouping starter pack feeds under category `<outline>` nodes.
- `[starterPacks.ts:starterSample]` — Static editorial demo article summary object rendered on onboarding previews.

## Invariants
- None

## Side Effects
- None

## Verification
- Run: `cd frontend && npm run check`
