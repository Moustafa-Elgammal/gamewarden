# How a call flows

Every tool call goes through the same steps, in the same order. The code is in
`internal/gateway` (`Service.call`). Expected failures are returned as results with a `code`.
Only transport problems are Go errors, so a caller fails closed.

```mermaid
flowchart TD
  A[Agent calls a tool] --> D[Admit: kill switch, rate limit]
  D -- refused --> X3[switched_off, rate_limited]
  D -- allowed --> B{Tool in the manifest?}
  B -- no --> X1[unknown_tool]
  B -- yes --> T{Sensitive tier?}
  T -- yes --> X9[tier_disabled]
  T -- no --> C{Grant scope allows the tier?}
  C -- no --> X2[scope_insufficient]
  C -- yes --> E{Arguments valid?}
  E -- no --> X4[invalid_arguments]
  E -- yes --> F{Tool needs confirmation?}
  F -- yes, not approved --> X5[confirmation_required or confirmation_denied]
  F -- approved or not needed --> G[Reserve: cooldown and daily caps]
  G -- refused --> X6[cooldown, a daily cap of the player or of the game]
  G -- reserved --> H[Signed call to the game]
  H -- nothing was sent --> R[Release the reservation]
  R --> X7[backend_unavailable]
  H -- cut off, timed out or 5xx --> K[Keep the reservation]
  K --> X8[outcome_unknown]
  H -- answered --> S[Settle: keep on success, release on a denial]
  S --> Z[Result to the agent]
  X1 --> L[Audit event]
  X2 --> L
  X3 --> L
  X4 --> L
  X5 --> L
  X6 --> L
  X7 --> L
  X8 --> L
  X9 --> L
  Z --> L
```

## The steps

1. **Admit.** Checks the kill switches and the per-minute rate limit. Every attempt is counted, whatever
   comes of it. A call that a kill switch stops is the one exception.
2. **Lookup.** The tool must exist in the active manifest. Otherwise `unknown_tool`, counted as a read.
   A sensitive tool is `tier_disabled`, counted the same way.
3. **Scope.** A coach grant cannot call action tools, even if the agent guesses a name. The attempt
   counts as a read, like one for a name that does not exist, so the limit gives no hint.
4. **Validate.** Types, ranges, enums, required arguments, string length, no trailing data.
5. **Confirmation gate.** Only for tools with `confirm: true`. Without the player's approval the
   call stops here.
6. **Reserve.** Claims the cooldown, the daily caps of the player and those of the whole game before the call, in one step. So a tool with a cooldown runs one
   call at a time for each player.
7. **Signed call.** The connector sends a signed request to your backend (or down the relay socket).
8. **Settle.** A call that worked, or may have, keeps the claim. A refusal, or a call that was never
   sent, releases it.
9. **Audit.** One event per attempt, whatever the outcome, with a hash of the arguments.

## Why this order

- **Rate limit before validation.** If invalid calls were free, an agent could hammer the gateway
  with garbage at no cost. Counting every attempt keeps the limit honest. This is a rule in
  `AGENTS.md`: never move it after validation.
- **Validate before Reserve.** A call with bad arguments must not use up a cap or start a cooldown.
- **Reserve before the call.** Two calls at the same moment cannot both pass a cap, because the
  claim is made first. This is why concurrent calls cannot exceed a daily amount.
- **Release when nothing happened.** If the game could not be reached, or said no, the player gets the
  cap and the approval back and no cooldown starts.
- **Count what may have happened.** When a call is cut off, the game may have acted. If such a call were
  free, an agent could repeat an action by hanging up each time. The
  [table](../PROTOCOL.md#when-a-call-counts) lists every case.
- **The approval is one use.** It is bound to the exact tool and arguments. It is returned only if the
  call certainly did not happen.
- **Audit always.** Bookkeeping (release, settle, audit) runs even if the agent disconnects, with
  a 5 second limit of its own that starts when the call is over, so a cancelled request still leaves a record and is counted.

## Two answers worth knowing

- **`backend_unavailable`**: the gateway could not reach the game, or a read failed. Nothing was changed.
- **`outcome_unknown`**: the call was cut off after it may have reached the game, or the game answered
  5xx. The game may or may not have applied it, so it counts. The agent should check state before trying
  again, and a tool with `confirm` needs a new approval.

## Policy outages fail closed

If the policy store (Redis) cannot be reached, Admit and Reserve return `policy_unavailable` and
the call is refused, reads included. The same goes for the confirmation store
(`confirmation_unavailable`). See [tiers and policy](tiers-and-policy.md).

## More

[Architecture](../ARCHITECTURE.md), [security model](../SECURITY-MODEL.md), and the
[signed request protocol](../PROTOCOL.md).
