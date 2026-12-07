import { beforeAll, describe, expect, test } from 'bun:test';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import i18n from '@/i18n';
import type { AnthropicResetGrant, AnthropicResetGrantStatus } from '@/services/api/claudeResetGrants';
import { ClaudeResetGrantChoices } from '@/features/quota/providers/claude/ClaudeResetGrantPicker';
import {
  resetGrantDescription,
  resetGrantKind,
  resetGrantScope,
} from '@/features/quota/providers/claude/resetGrantChoices';

const now = Date.parse('2026-11-18T12:00:00Z');
const weekly: AnthropicResetGrant = {
  id: 'standard-weekly',
  label: 'Standard weekly offer',
  resetsTotal: 1,
  resetsLeft: 1,
  startsAt: null,
  endsAt: '2027-01-01T12:00:00Z',
  clears: ['seven_day'],
  paused: false,
  usableNow: true,
  useRequiresLimit: false,
  percentUsed: {},
  type: 'weekly',
  givesBackWeekly: false,
};
const fable: AnthropicResetGrant = {
  ...weekly,
  id: 'fable-launch',
  label: 'Fable launch offer',
  resetsTotal: 3,
  resetsLeft: 2,
  type: 'full',
  givesBackWeekly: true,
  clears: ['five_hour', 'seven_day'],
  endsAt: '2027-03-09T07:59:00Z',
};
const status = (grants: AnthropicResetGrant[]): AnthropicResetGrantStatus => ({
  eligible: true,
  ineligibleReason: null,
  atLimit: true,
  grants,
  nextGrantId: fable.id,
  weeklyResetsAt: '2026-11-20T12:00:00Z',
  cooldownUntil: null,
});
const render = (grants: AnthropicResetGrant[], disabled = false) =>
  renderToStaticMarkup(
    createElement(ClaudeResetGrantChoices, {
      status: status(grants),
      now,
      disabled,
      onChoose: () => {},
    })
  );

beforeAll(async () => {
  await i18n.changeLanguage('en');
});

describe('Claude reset scope', () => {
  test('Fable refund flag overrides a full type and shared weekly windows', () => {
    expect(resetGrantKind(fable)).toBe('fable');
    expect(resetGrantDescription(i18n.t, fable)).toBe(
      'Restores weekly usage spent on Fable. Usage from other models stays. Also restores the whole 5-hour allowance.'
    );
    expect(resetGrantKind({ ...fable, givesBackWeekly: false })).toBe('full');
    expect(resetGrantKind(weekly)).toBe('weekly');
  });

  test('legacy windows describe known scope without using the label as a classifier', () => {
    expect(resetGrantKind({ ...weekly, type: null, clears: ['five_hour'] })).toBe('session');
    expect(resetGrantKind({ ...weekly, type: null })).toBe('weekly');
    expect(resetGrantKind({ ...fable, type: null, givesBackWeekly: false })).toBe('full');
    expect(resetGrantKind({ ...weekly, type: null, clears: [], label: 'Fable weekly reset' })).toBe(
      'unknown'
    );
  });

  test('reviewed scope is stable across window ordering but differs for Fable and full resets', () => {
    expect(resetGrantScope(fable)).toBe(
      resetGrantScope({ ...fable, clears: ['seven_day', 'five_hour'] })
    );
    expect(resetGrantScope(fable)).not.toBe(
      resetGrantScope({ ...fable, givesBackWeekly: false })
    );
  });
});

describe('Claude reset choices', () => {
  test('shows separate names, scopes, counts, expiries and actions for both offers', () => {
    const markup = render([fable, weekly]);
    const rows = [...markup.matchAll(/<li\b[^>]*>([\s\S]*?)<\/li>/g)].map((match) => match[1]);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toContain('Fable-only reset');
    expect(rows[0]).toContain('Fable launch offer');
    expect(rows[0]).toContain('Usage from other models stays.');
    expect(rows[0]).toContain('2 / 3 resets remaining');
    expect(rows[0]).toContain('2027');
    expect(rows[0]).toContain('Choose Fable launch offer');
    expect(rows[0]).not.toContain('full standard weekly allowance');
    expect(rows[1]).toContain('Full weekly reset');
    expect(rows[1]).toContain('Restores the full standard weekly allowance.');
    expect(rows[1]).toContain('1 / 1 resets remaining');
    expect(rows[1]).toContain('Choose Standard weekly offer');
    expect(markup.match(/<button\b/g)).toHaveLength(2);
    expect(markup).not.toContain('disabled=""');
  });

  test('unavailable and unknown-scope offers are visible but cannot be chosen', () => {
    const markup = render([
      { ...fable, paused: true },
      { ...weekly, type: null, clears: [], label: '' },
    ]);
    expect(markup.match(/<button\b[^>]*disabled=""/g)).toHaveLength(2);
    expect(markup).toContain('This offer cannot be used right now.');
    expect(markup).toContain('The reset scope is not provided.');
    expect(markup).toContain('Choose Reset offer');
  });

  test('spent offers are hidden and account actions can be disabled together', () => {
    expect(render([{ ...weekly, resetsLeft: 0 }])).toContain('No reset offers are available');
    const markup = render([fable, weekly], true);
    expect(markup.match(/<button\b[^>]*disabled=""/g)).toHaveLength(2);
  });
});
