import React from 'react';
import { t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';

import { catalogEntityGraphQuery } from '../platform/admin/catalogEntitiesQueries';
import {
  usePerformerDetailsForm,
  performerDetailFields,
  numericPerformerFields,
  type PerformerDetailField,
} from '../hooks/usePerformerDetailsForm';

const fieldLabel = (field: PerformerDetailField): string => {
  switch (field) {
    case 'aliases':
      return t`Aliases`;
    case 'gender':
      return t`Gender`;
    case 'birth_date':
      return t`Born`;
    case 'death_date':
      return t`Died`;
    case 'country':
      return t`Country`;
    case 'ethnicity':
      return t`Ethnicity`;
    case 'eye_color':
      return t`Eye color`;
    case 'hair_color':
      return t`Hair color`;
    case 'height_cm':
      return t`Height (cm)`;
    case 'band_size':
      return t`Band`;
    case 'cup_size':
      return t`Cup`;
    case 'waist_size':
      return t`Waist`;
    case 'hip_size':
      return t`Hip`;
    case 'breast_type':
      return t`Breast type`;
    case 'career_start_year':
      return t`Career start`;
    case 'career_end_year':
      return t`Career end`;
    case 'tattoos':
      return t`Tattoos`;
    case 'piercings':
      return t`Piercings`;
  }
};

export const PerformerDetailInputs: React.FC<{
  form: ReturnType<typeof usePerformerDetailsForm>;
}> = ({ form }) => (
  <div className="mt-6 grid gap-4 sm:grid-cols-2">
    {performerDetailFields.map((field) => {
      const multiline = field === 'aliases' || field === 'tattoos' || field === 'piercings';
      const date = field === 'birth_date' || field === 'death_date';
      const className =
        'mt-2 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-900 px-3 py-2 text-pearl-100 outline-none focus:border-crimson-500 focus:ring-1 focus:ring-crimson-500 disabled:opacity-50';
      return (
        <label
          key={field}
          className={`block min-w-0 text-sm text-pearl-400 ${field === 'aliases' ? 'sm:col-span-2' : ''}`}
        >
          {fieldLabel(field)}
          {multiline ? (
            <textarea
              value={form.values[field]}
              disabled={form.save.isPending}
              rows={3}
              placeholder={field === 'aliases' ? t`One name per line` : undefined}
              maxLength={8000}
              onChange={(event) => form.setValue(field, event.target.value)}
              className={className}
            />
          ) : (
            <input
              value={form.values[field]}
              disabled={form.save.isPending}
              type={numericPerformerFields.has(field) ? 'number' : 'text'}
              min={numericPerformerFields.has(field) ? 1 : undefined}
              step={
                numericPerformerFields.has(field)
                  ? field.endsWith('_year')
                    ? 1
                    : 'any'
                  : undefined
              }
              maxLength={date ? 10 : 240}
              placeholder={date ? t`YYYY, YYYY-MM or YYYY-MM-DD` : undefined}
              onChange={(event) => form.setValue(field, event.target.value)}
              className={className}
            />
          )}
        </label>
      );
    })}
  </div>
);

const PerformerBodyFields: React.FC<{ libraryId: string; entityId: string }> = ({
  libraryId,
  entityId,
}) => {
  const entityQuery = useQuery(catalogEntityGraphQuery(libraryId, entityId));
  const form = usePerformerDetailsForm(libraryId, entityId, entityQuery.data);
  if (!entityQuery.data)
    return (
      <p role={entityQuery.isError ? 'alert' : 'status'} className="text-sm text-pearl-400">
        {entityQuery.isError ? t`This performer could not be loaded.` : t`Loading…`}
      </p>
    );
  return (
    <form
      className="mb-6 grid gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        if (form.dirty && form.values.name.trim()) form.save.mutate();
      }}
    >
      <label className="grid gap-1.5 text-sm text-pearl-300">
        {t`Name`}
        <input
          required
          maxLength={240}
          value={form.values.name}
          disabled={form.save.isPending}
          onChange={(event) => form.setValue('name', event.target.value)}
          className="min-h-[44px] rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
        />
      </label>
      <label className="grid gap-1.5 text-sm text-pearl-300">
        {t`Description`}
        <textarea
          rows={3}
          maxLength={16384}
          value={form.values.description}
          disabled={form.save.isPending}
          onChange={(event) => form.setValue('description', event.target.value)}
          className="rounded-md border border-noir-600 bg-noir-850 px-3 py-2 text-pearl-100"
        />
      </label>
      <PerformerDetailInputs form={form} />
      {form.save.isError && (
        <p role="alert" className="text-sm text-crimson-300">
          {form.save.error.message}
        </p>
      )}
      <div className="flex items-center gap-3">
        <button
          type="submit"
          disabled={form.save.isPending || !form.dirty || !form.values.name.trim()}
          className="min-h-[44px] rounded-md bg-crimson-600 px-4 text-sm font-medium text-pearl-50 hover:bg-crimson-500 disabled:opacity-50"
        >
          {form.save.isPending ? t`Saving…` : t`Save details`}
        </button>
        {form.save.isSuccess && !form.dirty && (
          <span className="text-sm text-emerald-300">{t`Saved`}</span>
        )}
      </div>
    </form>
  );
};
export default PerformerBodyFields;
