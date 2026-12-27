---
summary: Schedule a clean end-of-turn rollover of the main conversation into a fresh runtime session with a compact structured handoff.
---

# `session_rollover`

Use `session_rollover` (Main only) when conversation context is bloated, cluttered with stale tool outputs/screenshots, or switching to a fresh topic, so the next turn opens in a clean runtime session seeded with a compact structured brief.

## When to use

- When prompted by a conversation continuity checkpoint or when context fatigue degrades quality.

## Common pitfalls

- **Does not interrupt the current turn**: finish your concise reply normally; atomic cutover executes right after your reply persists.
- **Carry ONLY what is still open**: omit finished/shipped items, secrets, raw logs, and anything already persisted in to-dos, decisions, or knowledge pages.
- **Aim for <=12 KB total** (hard truncation past 32 KB, `notes` cut first).
- **15-minute default cooldown**: set `force: true` only when immediate rollover is truly needed.
