import { useId, useState, type FormEvent } from 'react';
import { t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';
import { useAdminMutation } from '../../../platform/admin/adminMutation';
import {
  processingMonitorQuery,
  processingPolicyPatchMutation,
} from '../../../platform/admin/processingControl';

export default function BackgroundProcessorAdmin() {
  const id = useId();
  const query = useQuery(processingMonitorQuery());
  const currentPercent = query.data?.backgroundCPUPercent;
  const heavy = query.data?.heavyBackground;
  const [draft, setDraft] = useState<string>();
  const [submitted, setSubmitted] = useState(false);
  const change = useAdminMutation(processingPolicyPatchMutation, {
    onSuccess: () => {
      setDraft(undefined);
      setSubmitted(false);
    },
  });
  const value = draft ?? String(currentPercent);
  const percent = Number(value);
  const valid = Number.isInteger(percent) && percent >= 10 && percent <= 100;
  const invalid = submitted && !valid;

  if (query.isSuccess && currentPercent === undefined) return null;

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (change.isPending || currentPercent === undefined) return;
    setSubmitted(true);
    if (!valid) {
      event.currentTarget.querySelector<HTMLInputElement>('input:invalid')?.focus();
      return;
    }
    change.mutate({ backgroundCPUPercent: percent });
  }

  return (
    <section aria-labelledby={`${id}-title`} className="my-8 space-y-3">
      <h2 id={`${id}-title`} className="text-lg font-semibold text-pearl-50">
        {t`Background processor limit`}
      </h2>
      {query.isPending && <p role="status" className="text-sm text-pearl-400">{t`Loading…`}</p>}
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
      {currentPercent !== undefined && (
        <form
          aria-labelledby={`${id}-title`}
          className="space-y-2 text-sm"
          noValidate
          onSubmit={save}
        >
          <label htmlFor={id} className="block">
            {t`Background work may use up to ${currentPercent}% of the processor`}
          </label>
          <p id={`${id}-range`} className={invalid ? 'text-crimson-200' : 'text-pearl-400'}>
            {t`Enter a whole number from 10 to 100.`}
          </p>
          <div className="flex flex-wrap items-center gap-3">
            <input
              id={id}
              type="number"
              min={10}
              max={100}
              step={1}
              required
              value={value}
              disabled={change.isPending}
              aria-invalid={invalid || undefined}
              aria-describedby={`${id}-range`}
              className="min-h-[44px] w-28 rounded-md border border-noir-600 bg-noir-850 px-2 text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
              onChange={(event) => setDraft(event.target.value)}
            />
            <button
              type="submit"
              disabled={change.isPending || value === String(currentPercent)}
              className="min-h-[44px] rounded-md border border-noir-600 px-3 text-pearl-200 hover:bg-noir-800 disabled:opacity-45"
            >
              {t`Save`}
            </button>
            {change.isSuccess && draft === undefined && <p role="status">{t`Saved`}</p>}
          </div>
          {change.isError && (
            <p role="alert" className="text-crimson-200">
              {t`Could not save processing settings. Try again.`}
            </p>
          )}
        </form>
      )}
      {heavy && (
        <div className="space-y-1 text-sm" role="status">
          <p className="text-amber-300">
            {heavy.mode === 'slow'
              ? t`The GPU has been unavailable for 24 hours; heavy VR work is running on the processor slowly`
              : t`Heavy background work is held until the GPU recovers.`}
          </p>
          <p className="text-pearl-300">
            {t`Check GPU access, driver health, and the Media devices status below.`}
          </p>
          <p className="flex gap-2 text-pearl-300">
            {t`Heavy background jobs waiting`}
            <span className="tabular-nums">{heavy.queued.toLocaleString()}</span>
          </p>
        </div>
      )}
    </section>
  );
}
