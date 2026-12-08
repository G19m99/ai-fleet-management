import { describe, expect, test } from 'bun:test';
import {
  anthropicResetGrantBlocker,
  parseAnthropicResetGrantStatus,
} from '../src/services/api/claudeResetGrants';

const standard = {
  id: 'standard-weekly',
  label: 'Free limit reset',
  resets_total: 1,
  resets_left: 1,
  usable_now: true,
  type: 'full',
  gives_back_weekly: false,
  clears: ['five_hour', 'seven_day'],
};

describe('Claude reset grant type metadata', () => {
  test('keeps a Fable refund distinct even when both grants have type full', () => {
    const status = parseAnthropicResetGrantStatus({
      eligible: true,
      at_limit: true,
      grants: [
        standard,
        {
          ...standard,
          id: 'fable-launch',
          gives_back_weekly: true,
          clears: ['five_hour', 'seven_day_overage_included'],
        },
      ],
      next_grant_id: standard.id,
    })!;

    expect(status.grants[0]).toMatchObject({ type: 'full', givesBackWeekly: false });
    expect(status.grants[1]).toMatchObject({
      type: 'full',
      givesBackWeekly: true,
      clears: ['five_hour', 'seven_day_overage_included'],
    });
    expect(status.nextGrantId).toBe(standard.id);
  });

  test('keeps the provider usability decision and its explanation', () => {
    const status = parseAnthropicResetGrantStatus({
      eligible: true,
      at_limit: true,
      grants: [
        {
          ...standard,
          usable_now: false,
          gives_back_weekly: true,
          blocking: ['seven_day', 'seven_day_opus', 'future_window'],
          unavailable_reason: 'blocked_seven_day',
        },
      ],
    })!;

    expect(status.grants[0].blocking).toEqual(['seven_day', 'seven_day_opus']);
    expect(status.grants[0].unavailableReason).toBe('blocked_seven_day');
    expect(anthropicResetGrantBlocker(status, standard.id)).toBe('not_usable');
  });

  test('older payloads remain readable without type metadata', () => {
    const legacy = {
      id: standard.id,
      resets_total: 1,
      resets_left: 1,
      usable_now: true,
      clears: ['five_hour', 'seven_day'],
    };
    const status = parseAnthropicResetGrantStatus({ eligible: true, grants: [legacy] })!;
    expect(status.grants[0]).toMatchObject({
      type: null,
      givesBackWeekly: false,
      blocking: [],
      unavailableReason: null,
    });
  });

  test('does not turn malformed Fable metadata into a standard full reset', () => {
    expect(
      parseAnthropicResetGrantStatus({
        eligible: true,
        grants: [{ ...standard, gives_back_weekly: 'true' }],
      })
    ).toBeNull();
  });
});
