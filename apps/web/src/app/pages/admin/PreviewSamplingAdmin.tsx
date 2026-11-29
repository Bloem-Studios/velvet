import { useId, useState, type FormEvent } from 'react';
import { t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';
import { useAdminMutation } from '../../../platform/admin/adminMutation';
import {
  processingMonitorQuery,
  processingPolicyPatchMutation,
} from '../../../platform/admin/processingControl';
import type { PreviewSampling, PreviewSkip } from '../../../platform/velvet/generated';

type SkipDraft = { unit: PreviewSkip['unit']; value: string };
type SamplingDraft = Record<keyof PreviewSampling, SkipDraft>;

const controlClass =
  'min-h-[44px] rounded-md border border-noir-600 bg-noir-850 px-2 text-sm text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400';

function toDraft(skip: PreviewSkip): SkipDraft {
  return { unit: skip.unit, value: String(skip.value) };
}

function maxSkip(unit: PreviewSkip['unit']): number {
  return unit === 'seconds' ? 600 : 45;
}

function validSkip(skip: SkipDraft): boolean {
  const value = Number(skip.value);
  return skip.value !== '' && Number.isInteger(value) && value >= 0 && value <= maxSkip(skip.unit);
}

function SkipField({
  label,
  draft,
  showError,
  onChange,
}: {
  label: string;
  draft: SkipDraft;
  showError: boolean;
  onChange: (draft: SkipDraft) => void;
}) {
  const id = useId();
  const maximum = maxSkip(draft.unit);
  const invalid = showError && !validSkip(draft);

  return (
    <div className="space-y-1">
      <div className="flex flex-wrap items-end gap-2">
        <div className="flex flex-col gap-1">
          <label id={`${id}-label`} htmlFor={id}>
            {label}
          </label>
          <input
            id={id}
            className={`${controlClass} w-28`}
            type="number"
            min={0}
            max={maximum}
            step={1}
            required
            value={draft.value}
            aria-invalid={invalid || undefined}
            aria-describedby={invalid ? `${id}-error` : undefined}
            onChange={(event) => onChange({ ...draft, value: event.target.value })}
          />
        </div>
        <div className="flex flex-col gap-1">
          <label id={`${id}-unit-label`} htmlFor={`${id}-unit`}>
            {t`Unit`}
          </label>
          <select
            id={`${id}-unit`}
            className={controlClass}
            aria-labelledby={`${id}-label ${id}-unit-label`}
            value={draft.unit}
            onChange={(event) =>
              onChange({ ...draft, unit: event.target.value === 'percent' ? 'percent' : 'seconds' })
            }
          >
            <option value="seconds">{t`Seconds`}</option>
            <option value="percent">{t`Percent`}</option>
          </select>
        </div>
      </div>
      {invalid && (
        <p id={`${id}-error`} className="text-crimson-200">
          {t`Enter a whole number from 0 to ${maximum}.`}
        </p>
      )}
    </div>
  );
}

export default function PreviewSamplingAdmin() {
  const headingId = useId();
  const query = useQuery(processingMonitorQuery());
  const stored = query.data?.previewSampling;
  const [draft, setDraft] = useState<Partial<SamplingDraft>>({});
  const [submitted, setSubmitted] = useState(false);
  const change = useAdminMutation(processingPolicyPatchMutation, {
    onSuccess: () => {
      setDraft({});
      setSubmitted(false);
    },
  });

  if (!stored && query.isSuccess) return null;

  const form = stored && {
    start: draft.start ?? toDraft(stored.start),
    end: draft.end ?? toDraft(stored.end),
  };
  const save = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!form || change.isPending) return;
    setSubmitted(true);
    if (!validSkip(form.start) || !validSkip(form.end)) {
      event.currentTarget.querySelector<HTMLInputElement>('input:invalid')?.focus();
      return;
    }
    change.mutate({
      previewSampling: {
        start: { ...form.start, value: Number(form.start.value) },
        end: { ...form.end, value: Number(form.end.value) },
      },
    });
  };

  return (
    <section className="my-8 space-y-3" aria-labelledby={headingId}>
      <h2 id={headingId} className="text-lg font-semibold text-pearl-50">
        {t`Preview sampling`}
      </h2>
      {query.isError && (
        <div role="alert" className="text-sm text-pearl-300">
          {t`Could not load background activity.`}
          <button
            type="button"
            className="ms-3 min-h-[44px] text-crimson-300 underline"
            onClick={() => void query.refetch()}
          >
            {t`Try again`}
          </button>
        </div>
      )}
      {query.isPending && (
        <p role="status" className="text-sm text-pearl-400">
          {t`Loading…`}
        </p>
      )}
      {form && (
        <form aria-labelledby={headingId} className="space-y-3 text-sm" noValidate onSubmit={save}>
          <p className="text-pearl-400">
            {t`Hover previews skip the start and end of a scene. Each skip is limited to 5% on clips shorter than 25 seconds. Skips entered in seconds are always limited to 5%.`}
          </p>
          <fieldset disabled={change.isPending} className="flex flex-wrap gap-x-6 gap-y-3">
            <SkipField
              label={t`Skip at start`}
              draft={form.start}
              showError={submitted}
              onChange={(start) => setDraft((current) => ({ ...current, start }))}
            />
            <SkipField
              label={t`Skip at end`}
              draft={form.end}
              showError={submitted}
              onChange={(end) => setDraft((current) => ({ ...current, end }))}
            />
          </fieldset>
          <div className="flex flex-wrap items-center gap-3">
            <button
              type="submit"
              disabled={change.isPending || Object.keys(draft).length === 0}
              className="min-h-[44px] rounded-md border border-noir-600 px-3 text-pearl-200 hover:bg-noir-800 disabled:opacity-45"
            >
              {t`Save`}
            </button>
            {change.isSuccess && Object.keys(draft).length === 0 && <p role="status">{t`Saved`}</p>}
            {change.isError && (
              <p role="alert" className="text-crimson-200">
                {t`Could not save processing settings. Try again.`}
              </p>
            )}
          </div>
        </form>
      )}
    </section>
  );
}
