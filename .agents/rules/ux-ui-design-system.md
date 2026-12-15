---
description: Compose Seaport UX/UI Design System tokens, layout discipline, accessibility, and EN/TH parity rules for web/src/**.
---

# Compose Seaport UX/UI Design System Rule

When modifying frontend code under `web/src/**`:

1. **Use Shared Design Tokens (`web/src/index.css`):**
   - Prefer `.seaport-card`, `.seaport-card-interactive`, `.seaport-input`, `.seaport-btn-primary`, `.seaport-btn-secondary`, `.seaport-badge-{ok,warn,err,info}`, `.seaport-kbd`, and `.seaport-pulse-dot` rather than duplicating raw border/background/focus strings.
   - Wrap numeric KPIs, percentages, memory figures, and counters in `.tabular-nums`.

2. **Information Architecture & Shell Discipline (`web/src/App.tsx`):**
   - Keep sidebar routes grouped across the 4 operational planes (`Overview`, `Compute & Workloads`, `Delivery & Fleet`, `Governance`) using `t.navGroups`.
   - Maintain responsive mobile drawer parity (`lg:hidden` hamburger trigger + backdrop drawer) and keep main content bounded at `max-w-[1600px]`.

3. **System Design Visibility:**
   - Surface causal architecture and distributed tradeoffs in `ArchitecturePage.tsx` and contextual panels (outbound `yamux` tunnel health, `maintenance` cordon states, File-First SHA-256 disk drift, Vault envelope boundaries, and Organization stack quota utilization).

4. **Accessibility & i18n Parity:**
   - Ensure interactive buttons and controls have accessible labels/titles and preserve `focus-visible` states.
   - Keep `web/src/i18n/en.ts` (`TranslationDict`) and `web/src/i18n/th.ts` strictly synchronized with zero TypeScript errors.
