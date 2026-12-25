# EasyManager web console

React 19, TypeScript, Vite and Tailwind 4. The build is embedded in the Go binary (`embed.go`).

```sh
npm ci
EASYMANAGER_API=https://<host>:8443 npm run dev   # API calls are proxied to an EasyManager instance
npm run gen:api                                   # src/api/schema.d.ts from ../api/openapi.json
npm test                                          # node --test over src/lib (pure logic)
npm run lint && npm run build
```

## UI conventions

- The look is the family's (EasyDNS, EasyIMS, EasyOpen5GS): the same sign-in page, theme,
  sidebar and page layout. Labels are Title Case `Label: Value`.
- **The cluster diagram is shared, byte for byte**, with EasyOpen5GS (its source), EasyIMS and
  EasyDNS: `src/components/ha/ClusterDiagram.tsx`, `src/lib/cluster.ts`, `src/lib/clusterlayout.ts`
  and their tests, listed with their SHA-256 in `src/lib/cluster.shared.json`
  (`src/lib/clustershared.test.ts` fails when a copy drifts). Never edit them here: change them in
  EasyOpen5GS and run `scripts/sync-cluster-diagram.sh /path/to/EasyOpen5GS`.
- **Left-hand lists use `SideNav`** (`src/components/layout/SidePanel.tsx`): it fits its width to
  the longest name (mark names with `SideNavLabel`), resizes from its right edge, collapses to a
  rail, remembers width and collapsed state per page (`id`), and opens over the content in narrow
  windows. Don't hand-roll a fixed-width column. Its logic is in `src/lib/sidepanel.ts`.
- No side-tab accent borders: a selected or highlighted item gets a tinted full border with a soft
  fill, or a soft fill alone.
