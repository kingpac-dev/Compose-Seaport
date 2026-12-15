---
name: world-class-ux-ui-designer
description: >-
  Architects and elevates developer-platform and cloud-infrastructure UX/UI to international
  production standards grounded in System Design Concepts Every Software Engineer Should
  Understand. Use when designing or auditing multi-zone control planes, observability dashboards,
  visual hierarchy, design tokens, layout geometry, or keyboard-first navigation.
---

# World-Class UX/UI Designer & Systems Interface Architect

Transform developer consoles, hybrid control planes, and operational dashboards into crisp, scannable, high-trust interfaces that mirror how distributed systems actually work under the hood.

## Workflow Steps

1. **Separate Architectural Planes in Information Architecture (IA):**
   - Organize primary navigation into unambiguous operational planes so engineers never hunt across unrelated tools:
     - **Overview:** Control Plane telemetry, fleet health, live architecture topology.
     - **Compute & Workloads:** Declarative workloads (Stacks IDE), container/cluster resources, environments, blueprints.
     - **Delivery & Fleet:** Tenants/quotas/GitOps/reverse proxy, host nodes & backups, private OCI registries, migration bridges.
     - **Governance:** RBAC bindings, security posture scorecard, audit trails, system footprint.
   - Pair mobile-responsive slide-over navigation drawers (`<lg`) with sticky breadcrumb scope switchers (`Org / Project / Env`) and `Ctrl+K` command palettes.

2. **Enforce Precision Dark Telemetry Tokens & Visual Hierarchy:**
   - Apply deep slate backgrounds (`#020617` canvas, elevated `#0f172a` panels) with subtle `inset` top hairline highlights and refined `1px` borders — never harsh flat boxes or low-contrast gray-on-gray chrome.
   - Enforce `tabular-nums` on every numeric KPI, memory usage, percentage, duration, or port badge.
   - Reserve strong cyan/emerald/amber/rose color contrast strictly for semantic state (healthy, warning/drift, critical, primary CTA) while keeping body copy readable (WCAG AA contrast >= 4.5:1).
   - Provide `focus-visible` rings on interactive elements and respect `@media (prefers-reduced-motion: reduce)`.

3. **Translate System Design Concepts into Visual Surfaces:**
   - Review the mapping matrix at [references/system-design-ux-matrix.md](./references/system-design-ux-matrix.md).
   - Ensure every complex backend guarantee (Outbound mTLS tunnels, File-First `/opt/stacks` disk sync, WAL/PostgreSQL queue partitioning, 4-step Zero-Downtime rollout, Envelope Vault KEK->DEK isolation, Quotas, Drift checks) is surfaced with interactive clarity instead of hidden behind plain forms.

4. **Polish First-Impression Auth, Command Palette & Bento Layouts:**
   - Use asymmetric split-screen layouts on Setup Wizard and Login pages combining brand storytelling + architectural guarantees on desktop with high-focus forms.
   - Support full keyboard navigation (`ArrowUp`, `ArrowDown`, `Enter`, `Escape`) in `CommandPalette`.
   - Use balanced Bento grids on Dashboard views with scannable micro-bars, pulse indicators for online endpoints, and zero redundant noise.
   - Preserve 100% EN/TH bilingual parity via `TranslationDict`.

5. **Validate End-to-End:**
   - Run `npx tsc --noEmit` and `npm run build` cleanly in `web/`.
   - Rebuild the Go control plane binary so updated embedded assets (`//go:embed all:dist`) pass `go test ./...` and `./tests/security/...`.
