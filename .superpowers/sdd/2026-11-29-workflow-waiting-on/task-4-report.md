# Task 4 report: the "Waiting on" field

Status: DONE. Commit `f4a7b6e` ("web: show what a running workflow is waiting on").

## Implemented

- `web/src/components/WaitingOn.tsx`: `WaitingOn({ items, status, now, appId, store })`.
  - Returns `null` unless the status is `Running` or `Suspended`.
  - Renders `<div className="m span4 waiting">` with `.k` "Waiting on" and `.v mono`.
  - Chip text follows the spec's chip table:
    - external event: `external event <name> · timeout in <d>` / `· no timeout`
    - activity: `activity <name> · running <elapsed>` (elapsed clamped at 0)
    - child workflow: `child workflow <name> · <id>`
    - timer: `timer <name?> · fires in <d>`, with `formatDateTime(fireAt)` as the tooltip
    - retries: `retry <name?> · in <d>`
  - Countdowns of 0 or less show `due`.
  - Every chip is an `a.waitchip` to `#event-<index>`. The child-workflow chip is a `span.waitchip` holding two links: the row anchor and the child detail `Link` (`/workflows/<appId>/<id>`, plus `?store=` when set). It's a span because links can't be nested.
  - Suspended: an unlinked `resume` chip comes first, and every item chip gets `dim`.
  - Shows the first 4 items. `+N more` (`a.celllink.waitmore`) links to the fifth item's anchor.
  - Running with no open items shows the exact empty copy from Global Constraints, in `.faint`. A Suspended instance with no items shows only `resume`.
- `web/src/pages/WorkflowDetail.tsx`: renders `<WaitingOn items={openItems(orderedHistory, pairIndex)} status now={Date.now()} appId store />` as the last meta-grid child.
- `web/src/styles/theme.css`:
  - `.metagrid .m.span4 { grid-column: 1 / -1; }`
  - `.waitchips` (flex-wrap container)
  - `.waitchip`, based on `span.pairchip`, following the style guide's link-chip rules: `--text`, transparent fill, `--accent-bright` hover border plus underline. It has a 6px `--run-fg` dot (`::before`), so it reuses the running token with no new colour.
  - `.waitchip.dim` (opacity .55)
- `web/STYLEGUIDE.md`: documents `.m.span4` and `.waitchip` / `.waitchip.dim`.

## Tests

- New `describe('WorkflowDetail — Waiting on')` in `web/src/pages/WorkflowDetail.test.tsx`: 9 tests, the hide test parametrised over 4 statuses, so 12 cases.
  - Uses `vi.useFakeTimers({ toFake: ['Date'] })` and `vi.setSystemTime(NOW)`. Only `Date` is faked, so msw and react-query timers still run.
- Two existing tests (`links a SubOrchestrationCreated event…` and `child link includes ?store=…`) now find two `child-9` links, one in the timeline and one in the new chip. I scoped their link lookup to `.timeline`; their assertions are unchanged.

### RED

`cd web && npx vitest run src/pages/WorkflowDetail.test.tsx -t "Waiting on"`, before implementing:

```
Tests  8 failed | 4 passed | 49 skipped (61)
```

The failures came from `findByText('Waiting on')` not finding the label. The 4 that passed are the hide cases, which pass trivially while the field doesn't exist.

### GREEN

- `npx vitest run src/pages/WorkflowDetail.test.tsx`: 61 passed (61).
- `npx vitest run src/pages/WorkflowDetail.test.tsx src/test/styleguide.test.ts`: 84 passed.
- `npm test`: 158 files, 1711 tests passed.
- `npx eslint .`: 0 errors, 13 warnings, all already present before this task. None are in `WaitingOn.tsx`. The `_history` useMemo warning in `WorkflowDetail.tsx` is also older.
- `npx tsc --noEmit -p .`: clean.

## Files changed

- `web/src/components/WaitingOn.tsx` (new)
- `web/src/pages/WorkflowDetail.tsx`
- `web/src/pages/WorkflowDetail.test.tsx`
- `web/src/styles/theme.css`
- `web/STYLEGUIDE.md`

## Self-review

- The diff is limited to the brief's files plus the style guide note.
- No hex colours (the style guide guard test passes), and no warning or error tokens.
- `openItems` runs on every render (once a second while the instance is live). That's cheap. It sits after the early returns, so it couldn't be a hook anyway.
- `appId` comes from the route param, falling back to `execution.appId`, which matches the timeline's child link.

## Concerns or judgement calls

1. **Chip styling.** My first version gave the chip a `--run-bg` fill, but that breaks the style guide's link-chip rule (transparent fill, `--accent-bright` hover). I switched to a `--run-fg` dot. If the plan meant the chip should look like the running pill, that needs a decision.
2. **`resume` chip and the 4-chip limit.** `resume` doesn't count toward the 4, so a suspended instance can show 5 chips. `resume` is a plain `span` with `--text` colour, not the muted info-chip style, because it is the main thing to act on.
3. **Suspended with no open items** shows only `resume`, not the empty message. The brief only specifies the empty message for Running.
4. **Long names.** Chips are `white-space: nowrap`. A very long activity name or child instance ID could overflow the cell at narrow widths. Chips wrap onto new lines but aren't truncated.

## Fix round 1

Finding: long Waiting on chips were clipped on narrow screens (nowrap inside an overflow:hidden `.metagrid`).

Changes:
- `web/src/styles/theme.css`: `.waitchip` now has `min-width: 0; max-width: 100%; white-space: normal; overflow-wrap: anywhere`. Alignment changed from `center` to `flex-start` so the dot stays on the first line when text wraps; the dot gets `margin-top: .5em` to sit centred on that line. `.waitchip a` gets `min-width: 0` so the child instance ID link can shrink and break inside the two-link chip.
- `web/STYLEGUIDE.md`: Waiting on bullet now says chips wrap, never clip. (It did not describe nowrap before.)

Tests: no new unit test (jsdom cannot measure layout).
Command: `cd web && npx vitest run src/pages/WorkflowDetail.test.tsx`
Output: 1 file passed, 61 tests passed.
CSS check: rule review only, no browser render. Concern: the dot offset is an em estimate, not visually confirmed.
