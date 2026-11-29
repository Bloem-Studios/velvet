import { useId, useState, type FormEvent } from 'react';
import { t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';
import { useAdminMutation } from '../../../platform/admin/adminMutation';
import {
  processingMonitorQuery,
  processingPolicyPatchMutation,
} from '../../../platform/admin/processingControl';
import type { PreviewGenerationPolicy } from '../../../platform/velvet/generated';

type Mode = PreviewGenerationPolicy['mode'];
type Draft = { mode: Mode; perHour: string; gpu: boolean };

const MIN_PER_HOUR = 1;
const MAX_PER_HOUR = 600;

/**
 * The background policy for hover previews and scrubbers. Scenes on screen or opened
 * always get theirs promptly; this chooses how the rest of the backlog runs.
 */
export default function PreviewGenerationAdmin() {
  const id = useId();
  const query = useQuery(processingMonitorQuery());
  const policy = query.data?.previewGeneration;
  const backlog = query.data?.previewBacklog;
  const [draft, setDraft] = useState<Draft>();
  const [submitted, setSubmitted] = useState(false);
  const change = useAdminMutation(processingPolicyPatchMutation, {
    onSuccess: () => {
      setDraft(undefined);
      setSubmitted(false);
    },
  });

  // An older server has no policy; the processor limit above reports loading and errors.
  if (!policy) return null;

  const current: Draft = draft ?? {
    mode: policy.mode,
    perHour: String(policy.tricklePerHour),
    gpu: policy.backgroundGPU,
  };
  const perHour = Number(current.perHour);
  const validRate =
    current.perHour !== '' &&
    Number.isInteger(perHour) &&
    perHour >= MIN_PER_HOUR &&
    perHour <= MAX_PER_HOUR;
  const trickle = current.mode === 'trickle';
  // The rate only applies to the trickle, so only the trickle needs a valid one.
  const invalid = submitted && trickle && !validRate;
  const unchanged =
    current.mode === policy.mode &&
    current.perHour === String(policy.tricklePerHour) &&
    current.gpu === policy.backgroundGPU;
  const update = (next: Partial<Draft>) => setDraft({ ...current, ...next });
  const configuredPerHour = policy.tricklePerHour;

  const modes: { value: Mode; label: string; description: string }[] = [
    {
      value: 'trickle',
      label: t`Slow trickle`,
      description: t`A few starts each hour of each kind, on the processor unless the GPU is allowed.`,
    },
    {
      value: 'on_demand_only',
      label: t`On demand only`,
      description: t`Nothing runs until someone views or opens the scene.`,
    },
    {
      value: 'background',
      label: t`Run the whole backlog`,
      description: t`As fast as the processing lanes allow.`,
    },
  ];

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (change.isPending) return;
    setSubmitted(true);
    if (trickle && !validRate) {
      event.currentTarget.querySelector<HTMLInputElement>('input:invalid')?.focus();
      return;
    }
    // Another mode leaves the stored rate as it is unless a valid one was entered.
    change.mutate({
      previewGeneration: {
        mode: current.mode,
        ...(validRate ? { tricklePerHour: perHour } : {}),
        backgroundGPU: current.gpu,
      },
    });
  }

  return (
    <section aria-labelledby={`${id}-title`} className="my-8 space-y-3">
      <h2 id={`${id}-title`} className="text-lg font-semibold text-pearl-50">
        {t`Preview and scrubber backlog`}
      </h2>
      <p className="text-sm text-pearl-400">
        {t`Hover previews and scrubbers of scenes someone has on screen or opens are made right away, on the GPU when one is available. This setting chooses how the rest of the backlog runs.`}
      </p>
      <form aria-labelledby={`${id}-title`} className="space-y-3 text-sm" noValidate onSubmit={save}>
        <fieldset className="space-y-2" disabled={change.isPending}>
          <legend className="sr-only">{t`Backlog mode`}</legend>
          {modes.map((mode) => (
            <label key={mode.value} className="flex min-h-[44px] items-start gap-3">
              <input
                type="radio"
                name={`${id}-mode`}
                value={mode.value}
                checked={current.mode === mode.value}
                aria-describedby={`${id}-${mode.value}`}
                className="mt-1 accent-crimson-400"
                onChange={() => update({ mode: mode.value })}
              />
              <span>
                <span className="block text-pearl-100">{mode.label}</span>
                <span id={`${id}-${mode.value}`} className="block text-pearl-400">
                  {mode.description}
                </span>
              </span>
            </label>
          ))}
        </fieldset>
        <div className="space-y-1">
          <label htmlFor={`${id}-rate`} className="block">
            {t`Trickle starts an hour, of each kind`}
          </label>
          <p id={`${id}-range`} className={invalid ? 'text-crimson-200' : 'text-pearl-400'}>
            {t`Enter a whole number from 1 to 600.`}
          </p>
          <input
            id={`${id}-rate`}
            type="number"
            min={MIN_PER_HOUR}
            max={MAX_PER_HOUR}
            step={1}
            required
            value={current.perHour}
            disabled={change.isPending || !trickle}
            aria-invalid={invalid || undefined}
            aria-describedby={`${id}-range`}
            className="min-h-[44px] w-28 rounded-md border border-noir-600 bg-noir-850 px-2 text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-45"
            onChange={(event) => update({ perHour: event.target.value })}
          />
        </div>
        <label className="flex min-h-[44px] items-center gap-3">
          <input
            type="checkbox"
            checked={current.gpu}
            disabled={change.isPending || !trickle}
            className="accent-crimson-400"
            onChange={(event) => update({ gpu: event.target.checked })}
          />
          {t`Let the trickle use the GPU`}
        </label>
        <div className="flex flex-wrap items-center gap-3">
          <button
            type="submit"
            disabled={change.isPending || unchanged}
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
      <div className="space-y-1 text-sm text-pearl-300">
        <p>{t`Configured trickle: ${configuredPerHour} an hour of each kind`}</p>
        {backlog && <p id={`${id}-backlog`}>{t`Waiting in the backlog`}</p>}
        {backlog && (
          <dl aria-labelledby={`${id}-backlog`} className="flex flex-wrap gap-x-6 gap-y-1">
            {[
              { label: t`Hover previews`, value: backlog.previews },
              { label: t`VR hover previews`, value: backlog.stereoPreviews },
              { label: t`Scrubbers`, value: backlog.scrubbers },
            ].map((item) => (
              <div key={item.label} className="flex gap-2">
                <dt>{item.label}</dt>
                <dd className="tabular-nums">{item.value.toLocaleString()}</dd>
              </div>
            ))}
          </dl>
        )}
      </div>
    </section>
  );
}
