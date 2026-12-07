import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { Modal } from '@/components/ui/Modal';
import type {
  AnthropicResetGrant,
  AnthropicResetGrantStatus,
} from '@/services/api/claudeResetGrants';
import { formatDateTimeValue } from '@/utils/format';
import { resetGrantBlockerAt, resetGrantDescription, resetGrantKind } from './resetGrantChoices';
import styles from './ClaudeResetGrantPicker.module.scss';

type ChoicesProps = {
  status: AnthropicResetGrantStatus;
  now: number;
  disabled: boolean;
  onChoose: (grant: AnthropicResetGrant) => void;
};

/** Each upstream offer keeps its own scope, count, expiry and explicit action. */
export function ClaudeResetGrantChoices({ status, now, disabled, onChoose }: ChoicesProps) {
  const { t, i18n } = useTranslation();
  const grants = status.grants.filter((grant) => grant.resetsLeft > 0);
  if (!grants.length) return <p>{t('claude_reset.no_offers')}</p>;
  return (
    <ul className={styles.offers}>
      {grants.map((grant) => {
        const kind = resetGrantKind(grant);
        const title = t(`claude_reset.kind_${kind}`);
        const unavailable = resetGrantBlockerAt(status, grant.id, now);
        return (
          <li key={grant.id} className={styles.offer}>
            <h3>{title}</h3>
            {grant.label && <p className={styles.label}>{grant.label}</p>}
            <p>{resetGrantDescription(t, grant)}</p>
            <p className={styles.metadata}>
              {t('claude_reset.count', { left: grant.resetsLeft, total: grant.resetsTotal })}
              {' · '}
              {grant.endsAt
                ? formatDateTimeValue(grant.endsAt, i18n.language)
                : t('claude_reset.expiry_unknown')}
            </p>
            <p className={styles.metadata}>{t('claude_reset.offer_id', { id: grant.id })}</p>
            {unavailable && (
              <p className={styles.metadata}>{t('claude_reset.unavailable_offer')}</p>
            )}
            <Button
              variant="secondary"
              disabled={disabled || Boolean(unavailable)}
              onClick={() => onChoose(grant)}
            >
              {t('claude_reset.choose_offer', { label: grant.label || title })}
            </Button>
          </li>
        );
      })}
    </ul>
  );
}

export function ClaudeResetGrantPicker({
  status,
  now,
  disabled,
  onChoose,
  loading,
  message,
  onClose,
}: Omit<ChoicesProps, 'status'> & {
  status: AnthropicResetGrantStatus | null;
  loading: boolean;
  message: string;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Modal open title={t('claude_reset.choose')} onClose={onClose} width={600}>
      <p className={styles.intro}>{t('claude_reset.choose_hint')}</p>
      {loading ? (
        <p role="status">{t('claude_reset.loading')}</p>
      ) : message ? (
        <p role="alert">{t(`claude_reset.${message}`)}</p>
      ) : status ? (
        <ClaudeResetGrantChoices {...{ status, now, disabled, onChoose }} />
      ) : null}
    </Modal>
  );
}
