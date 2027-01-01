import { own } from './api';

// What a result code of the gateway means for staff. The full list is docs/reference/errors.md. A code that is
// not here is shown as it is, for example one that the game's own client sent.
const reasons: Record<string, string> = {
  unknown_tool: 'There is no such tool',
  scope_insufficient: 'This agent may only look',
  switched_off: 'Stopped by staff',
  tier_disabled: 'Sensitive tools are off',
  rate_limited: 'Too many calls in a minute',
  invalid_arguments: 'The agent sent a value that is not allowed',
  confirmation_required: 'Waits for the player to approve',
  confirmation_denied: 'The player said no',
  confirmation_in_use: 'The approved call is already running',
  confirmation_unavailable: 'Approvals did not work',
  cooldown: 'Too soon after the last call',
  daily_call_cap: 'Calls of the day are used up',
  daily_amount_cap: 'Over the amount of the day',
  game_daily_call_cap: 'All players together used up the calls of the day',
  game_daily_amount_cap: 'Over the amount of the day for all players together',
  policy_unavailable: 'The gateway could not check the limits',
  invalid_principal: 'The player id cannot be used',
  backend_rejected: 'The game refused it',
  backend_unavailable: 'The game did not answer',
  outcome_unknown: 'Cut off, it may have happened',
  client_offline: 'The player’s game is not open',
  client_busy: 'The player’s game is busy',
  client_error: 'The player’s game had an error',
  bad_backend_data: 'The game’s answer could not be read',
};
export const reason = (code: string) => own(reasons, code);
