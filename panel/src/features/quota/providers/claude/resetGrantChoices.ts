import type { TFunction } from 'i18next';
import {
  anthropicResetGrantBlocker,
  type AnthropicResetGrant,
  type AnthropicResetGrantStatus,
} from '@/services/api/claudeResetGrants';

/** Matches Claude Code: a weekly give-back takes precedence over type/clears. */
export function resetGrantKind(grant: AnthropicResetGrant) {
  if (grant.givesBackWeekly) return 'fable';
  // A model-scoped weekly window is not the standard weekly allowance. Do
  // not describe a future/scoped offer as a full reset without that window.
  const scopedWeekly = grant.clears.some(
    (window) => window !== 'five_hour' && window !== 'seven_day'
  );
  if (scopedWeekly && !grant.clears.includes('seven_day')) return 'unknown';
  if (grant.type) return grant.type;
  const session = grant.clears.includes('five_hour');
  const weekly = grant.clears.includes('seven_day');
  if (session && weekly) return 'full';
  if (session) return 'session';
  if (weekly) return 'weekly';
  return 'unknown';
}

export function resetGrantDescription(t: TFunction, grant: AnthropicResetGrant) {
  const kind = resetGrantKind(grant);
  if (kind === 'unknown') return t('claude_reset.scope_unspecified');
  const description = t(`claude_reset.description_${kind}`);
  return kind === 'fable' && grant.clears.includes('five_hour')
    ? `${description} ${t('claude_reset.fable_session')}`
    : description;
}

export function resetGrantBlockerAt(
  status: AnthropicResetGrantStatus,
  grantId: string,
  now: number
) {
  const blocker = anthropicResetGrantBlocker(status, grantId);
  if (blocker) return blocker;
  const grant = status.grants.find((item) => item.id === grantId)!;
  if (grant.startsAt && Date.parse(grant.startsAt) > now) return 'not_started';
  if (grant.endsAt && Date.parse(grant.endsAt) <= now) return 'grant_expired';
  if (status.cooldownUntil && Date.parse(status.cooldownUntil) > now) return 'cooldown';
  if (resetGrantKind(grant) === 'unknown') return 'unknown_scope';
  return null;
}

/** Bind confirmation to what was shown, even if an offer changes before the POST. */
export function resetGrantScope(grant: AnthropicResetGrant) {
  return JSON.stringify([
    grant.label,
    resetGrantKind(grant),
    [...grant.clears].sort(),
    grant.givesBackWeekly === true,
  ]);
}
