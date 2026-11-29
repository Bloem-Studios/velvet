import React from 'react';
import { t } from '@lingui/core/macro';
import { metadataFields, type MetadataField, type SceneMetadataDraft } from './sceneMetadataDraft';

interface Props {
  fields?: readonly MetadataField[];
  draft: SceneMetadataDraft;
  overrides: string[];
  resets: MetadataField[];
  onChange: (field: MetadataField, value: SceneMetadataDraft[MetadataField]) => void;
  onReset: (field: MetadataField) => void;
}
const inputClass =
  'mt-2 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-900 px-3 py-2 text-pearl-100 outline-none focus:border-crimson-500 focus:ring-1 focus:ring-crimson-500';

export default function SceneMetadataFields({
  fields = metadataFields,
  draft,
  overrides,
  resets,
  onChange,
  onReset,
}: Props) {
  const labels: Record<MetadataField, string> = {
    description: t`Description`,
    releaseDate: t`Release date`,
    studioCode: t`Studio code`,
    director: t`Director`,
    urls: t`URLs`,
    customFields: t`Custom fields`,
  };
  const resetButton = (field: MetadataField) =>
    overrides.includes(field) || resets.includes(field) ? (
      <button
        type="button"
        onClick={() => onReset(field)}
        aria-label={
          resets.includes(field)
            ? t`Keep ${labels[field]} manual value`
            : t`Reset ${labels[field]} to provider metadata`
        }
        className="min-h-[44px] text-start text-xs text-crimson-300 underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
      >
        {resets.includes(field) ? t`Reset on save · undo` : t`Use provider metadata`}
      </button>
    ) : null;
  return (
    <div className="mt-4 grid gap-4 sm:grid-cols-2">
      {fields
        .filter((field) => field !== 'customFields')
        .map((field) => (
          <div
            key={field}
            className={field === 'description' || field === 'urls' ? 'sm:col-span-2' : ''}
          >
            <label className="block text-sm text-pearl-400" htmlFor={`scene-edit-${field}`}>
              {labels[field]}
            </label>
            {field === 'description' || field === 'urls' ? (
              <textarea
                id={`scene-edit-${field}`}
                value={draft[field]}
                rows={field === 'description' ? 5 : 3}
                maxLength={field === 'description' ? 20000 : 204800}
                disabled={resets.includes(field)}
                onChange={(event) => onChange(field, event.target.value)}
                className={inputClass}
              />
            ) : (
              <input
                id={`scene-edit-${field}`}
                type={field === 'releaseDate' ? 'date' : 'text'}
                style={field === 'releaseDate' ? { colorScheme: 'dark' } : undefined}
                value={draft[field]}
                maxLength={500}
                disabled={resets.includes(field)}
                onChange={(event) => onChange(field, event.target.value)}
                className={inputClass}
              />
            )}
            {field === 'urls' && (
              <p className="mt-1 text-xs text-pearl-500">{t`One HTTP or HTTPS URL per line.`}</p>
            )}
            {resetButton(field)}
          </div>
        ))}
      {fields.includes('customFields') && (
        <fieldset className="border-t border-noir-700 pt-4 sm:col-span-2">
          <legend className="text-sm text-pearl-300">{labels.customFields}</legend>
          {draft.customFields.map((item, index) => (
            <div
              key={index}
              className="mt-2 grid grid-cols-[1fr_auto] gap-2 sm:grid-cols-[1fr_2fr_auto]"
            >
              <label className="text-sm text-pearl-400">
                {t`Field name`}
                <input
                  value={item.key}
                  required
                  maxLength={120}
                  disabled={resets.includes('customFields')}
                  onChange={(event) =>
                    onChange(
                      'customFields',
                      draft.customFields.map((entry, i) =>
                        i === index ? { ...entry, key: event.target.value } : entry
                      )
                    )
                  }
                  className={inputClass}
                />
              </label>
              <label className="col-start-1 row-start-2 text-sm text-pearl-400 sm:col-start-auto sm:row-start-auto">
                {t`Field value`}
                <input
                  value={item.value}
                  maxLength={2000}
                  disabled={resets.includes('customFields')}
                  onChange={(event) =>
                    onChange(
                      'customFields',
                      draft.customFields.map((entry, i) =>
                        i === index ? { ...entry, value: event.target.value } : entry
                      )
                    )
                  }
                  className={inputClass}
                />
              </label>
              <button
                type="button"
                disabled={resets.includes('customFields')}
                onClick={() =>
                  onChange(
                    'customFields',
                    draft.customFields.filter((_, i) => i !== index)
                  )
                }
                className="min-h-[44px] self-end px-2 text-sm text-pearl-400 focus-visible:ring-2 focus-visible:ring-crimson-400"
              >{t`Remove field`}</button>
            </div>
          ))}
          <div className="flex flex-wrap gap-4">
            <button
              type="button"
              disabled={resets.includes('customFields') || draft.customFields.length >= 50}
              onClick={() =>
                onChange('customFields', [...draft.customFields, { key: '', value: '' }])
              }
              className="min-h-[44px] text-sm text-pearl-300 focus-visible:ring-2 focus-visible:ring-crimson-400"
            >{t`Add field`}</button>
            {resetButton('customFields')}
          </div>
        </fieldset>
      )}
    </div>
  );
}
