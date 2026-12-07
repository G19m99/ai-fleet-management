import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNow } from '@/hooks/useNow';
import { useAuthStore } from '@/stores/useAuthStore';
import { useNotificationStore } from '@/stores';
import { apiClient } from '@/services/api/client';
import { resetRoutingCooldown } from '@/services/api/routingState';
import {
  AnthropicResetGrantError,
  type AnthropicResetGrant,
  type AnthropicResetGrantStatus,
} from '@/services/api/claudeResetGrants';
import type { AuthFileItem } from '@/types';
import { normalizeAuthIndex } from '@/utils/quota';
import {
  resetGrantOperations,
  RETRY_WINDOW_MS,
  ResetGrantPreflightError,
  resetGrantFailureMessageKey,
} from './resetGrantOperations';
import { resetGrantDescription, resetGrantKind, resetGrantScope } from './resetGrantChoices';
import { ClaudeResetGrantPicker } from './ClaudeResetGrantPicker';
import { readResetGrantsForCard, scheduleResetGrantRead } from './resetGrantReads';

/** Card-owned reads; the session-scoped journal owns spending and ambiguous retries. */
export function useClaudeResetGrants(
  file: AuthFileItem,
  enabled: boolean,
  disabled: boolean,
  refreshToken: unknown,
  onRefresh: () => void
) {
  const { t } = useTranslation();
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const [session] = useState(() => apiClient.getConnectionRevision());
  const sessionActive =
    connectionStatus === 'connected' && session === apiClient.getConnectionRevision();
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const showNotification = useNotificationStore((state) => state.showNotification);
  const now = useNow();
  const authIndex = normalizeAuthIndex(file.auth_index ?? file.authIndex);
  const key = JSON.stringify([file.name, authIndex]);
  const [status, setStatus] = useState<AnthropicResetGrantStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [reload, setReload] = useState(0);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerStatus, setPickerStatus] = useState<AnthropicResetGrantStatus | null>(null);
  const [pickerMessage, setPickerMessage] = useState('');
  const [reading, setReading] = useState(false);
  const readSequence = useRef(0);
  const lock = useRef(false);
  const generation = useRef(0);
  useEffect(() => {
    const version = ++generation.current;
    setStatus(null);
    if (!enabled || disabled || !sessionActive || !authIndex) return;
    let cancelled = false;
    const current = () =>
      !cancelled && version === generation.current && session === apiClient.getConnectionRevision();
    const cancelRead = scheduleResetGrantRead(() => {
      void readResetGrantsForCard(authIndex).then(
        (result) => {
          if (current()) {
            setStatus(result);
            setMessage('');
          }
        },
        (error: unknown) => {
          if (current()) {
            setMessage(
              error instanceof AnthropicResetGrantError && error.code === 'rate_limited'
                ? 'rate_limited'
                : 'read_error'
            );
          }
        }
      );
    }, current);
    return () => {
      cancelled = true;
      cancelRead();
      generation.current += 1;
    };
  }, [authIndex, key, enabled, disabled, sessionActive, session, refreshToken, reload]);

  const operation = resetGrantOperations.inspect(key);
  const pending = operation && !operation.code ? operation : undefined;
  const expired = Boolean(pending && now - pending.createdAt >= RETRY_WINDOW_MS);
  const blocked = disabled || !sessionActive || !authIndex || busy || reading || expired;
  const confirmGrant = (grant?: AnthropicResetGrant) => {
    if (blocked || lock.current || !authIndex) return;
    const selected = pending?.grantId ?? grant?.id;
    if (!selected) return;
    const label = pending
      ? pending.grantLabel || pending.grantId
      : grant!.label || t(`claude_reset.kind_${resetGrantKind(grant!)}`);
    const scope = pending ? undefined : resetGrantScope(grant!);
    const version = generation.current;
    const current = () =>
      session === apiClient.getConnectionRevision() && version === generation.current;
    showConfirmation({
      title: t('claude_reset.title'),
      message: pending ? (
        <>
          <p>{label}</p>
          <p>{t('claude_reset.retry_confirm', { name: file.name })}</p>
        </>
      ) : (
        <>
          <p>{t('claude_reset.confirm_offer', { name: file.name, label })}</p>
          <p>{resetGrantDescription(t, grant!)}</p>
        </>
      ),
      confirmText: t(pending ? 'claude_reset.retry' : 'claude_reset.confirm'),
      variant: 'primary',
      onConfirm: async () => {
        if (!current() || lock.current || useAuthStore.getState().connectionStatus !== 'connected')
          return;
        lock.current = true;
        setBusy(true);
        // Whether the reset POST may have gone out. A preflight refusal changed
        // nothing upstream, so it is not worth another rate-limited usage read.
        let claimed = false;
        try {
          const answer = await resetGrantOperations.run(key, authIndex, selected, scope);
          claimed = true;
          if (!current()) return;
          // The reset cleared the limits upstream, but the proxy still holds the
          // cooldown its earlier 429s set; drop it so routing uses the account again.
          // A local failure must not send the user back to spend another reset.
          if (!answer.unresolved && (answer.code === 'reset' || answer.code === 'already_used')) {
            await resetRoutingCooldown(authIndex).catch(() => {
              if (current()) showNotification(t('claude_reset.cooldown_clear_failed'), 'error');
            });
          }
          if (!current()) return;
          showNotification(
            t(`claude_reset.${answer.unresolved ? 'unknown' : answer.code}`),
            !answer.unresolved && (answer.code === 'reset' || answer.code === 'already_used')
              ? 'success'
              : 'error'
          );
        } catch (error: unknown) {
          claimed = !(error instanceof ResetGrantPreflightError);
          if (!current()) return;
          const unresolved = resetGrantOperations.inspect(key);
          showNotification(
            t(
              unresolved && !unresolved.code
                ? 'claude_reset.unknown'
                : error instanceof ResetGrantPreflightError && error.reason === 'scope_changed'
                  ? 'claude_reset.scope_changed'
                  : resetGrantFailureMessageKey(error),
              {
                code: error instanceof ResetGrantPreflightError ? error.reason : '',
              }
            ),
            'error'
          );
        } finally {
          lock.current = false;
          // A concurrent page-wide refresh can invalidate this read generation.
          // Release the local lock regardless, but never refresh a replacement account.
          setBusy(false);
          setReload((value) => value + 1);
          if (current() && claimed) onRefresh();
        }
      },
    });
  };

  const closePicker = () => {
    readSequence.current += 1;
    setPickerOpen(false);
    setReading(false);
  };
  // Lazy discovery: opening the picker reads offers, but can never spend one.
  const confirm = async () => {
    if (blocked || lock.current || !authIndex) return;
    if (pending) {
      confirmGrant();
      return;
    }
    const sequence = ++readSequence.current;
    const version = generation.current;
    const current = () =>
      sequence === readSequence.current &&
      version === generation.current &&
      session === apiClient.getConnectionRevision();
    setPickerOpen(true);
    setPickerStatus(null);
    setPickerMessage('');
    setReading(true);
    try {
      const result = await readResetGrantsForCard(authIndex);
      if (current()) {
        setPickerStatus(result);
        setStatus(result);
      }
    } catch (error) {
      if (current())
        setPickerMessage(
          error instanceof AnthropicResetGrantError && error.code === 'rate_limited'
            ? 'rate_limited'
            : 'read_error'
        );
    } finally {
      if (sequence === readSequence.current) {
        setReading(false);
        if (!current()) setPickerOpen(false);
      }
    }
  };
  return {
    count: status?.grants.reduce((sum, grant) => sum + grant.resetsLeft, 0) ?? null,
    grants: status?.grants ?? [],
    busy: busy || reading,
    blocked,
    confirm,
    message: pending ? (expired ? 'expired' : 'unknown') : message,
    buttonLabel: pending ? 'retry' : 'use',
    picker:
      pickerOpen && sessionActive && !disabled ? (
        <ClaudeResetGrantPicker
          status={pickerStatus}
          now={now}
          disabled={blocked}
          loading={reading}
          message={pickerMessage}
          onClose={closePicker}
          onChoose={(grant) => {
            closePicker();
            confirmGrant(grant);
          }}
        />
      ) : null,
  };
}
