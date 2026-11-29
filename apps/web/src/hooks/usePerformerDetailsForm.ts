import { useEffect, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import { updateCatalogEntity, type CatalogEntityGraph } from '../platform/admin/catalogEntitiesApi';
import { refreshCatalogEntity } from '../platform/admin/catalogEntitiesQueries';
import { setMetadataOverride } from '../platform/admin/metadataApi';
import { queryKeys } from '../platform/query/keys';
import { selectProfileClaims } from '../utils/metadataClaims';

export const performerDetailFields = [
  'aliases',
  'gender',
  'birth_date',
  'death_date',
  'country',
  'ethnicity',
  'eye_color',
  'hair_color',
  'height_cm',
  'band_size',
  'cup_size',
  'waist_size',
  'hip_size',
  'breast_type',
  'career_start_year',
  'career_end_year',
  'tattoos',
  'piercings',
] as const;
export type PerformerDetailField = (typeof performerDetailFields)[number];
type DetailField = PerformerDetailField | 'name' | 'description';

export const numericPerformerFields = new Set<PerformerDetailField>([
  'height_cm',
  'band_size',
  'waist_size',
  'hip_size',
  'career_start_year',
  'career_end_year',
]);

const claimText = (value: unknown, separator = ', '): string => {
  if (typeof value === 'number') return String(value);
  if (typeof value === 'string') return value;
  if (!Array.isArray(value)) return '';
  return value
    .map((item) => {
      if (typeof item === 'string') return item;
      if (!item || typeof item !== 'object') return '';
      const record = item as Record<string, unknown>;
      return [record.location, record.description]
        .filter((part) => typeof part === 'string')
        .join(' — ');
    })
    .filter(Boolean)
    .join(separator);
};

const serializeDetail = (field: PerformerDetailField, text: string): unknown => {
  const value = text.trim();
  if (!value) return null;
  if (field === 'aliases')
    return [
      ...new Set(
        value
          .split('\n')
          .map((alias) => alias.trim())
          .filter(Boolean)
      ),
    ];
  if (numericPerformerFields.has(field)) {
    const number = Number(value);
    if (
      !Number.isFinite(number) ||
      number <= 0 ||
      (field.endsWith('_year') && !Number.isInteger(number))
    ) {
      throw new Error(t`Check the dates and measurements before saving.`);
    }
    return number;
  }
  if (field === 'birth_date' || field === 'death_date') {
    // Keep source precision: a known year must not acquire an invented month or day.
    const parts = /^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$/.exec(value);
    const date = new Date(
      `${value}${value.length === 4 ? '-01-01' : value.length === 7 ? '-01' : ''}T00:00:00Z`
    );
    if (!parts || !Number.isFinite(date.getTime()) || !date.toISOString().startsWith(value)) {
      throw new Error(t`Check the dates and measurements before saving.`);
    }
  }
  return field === 'country' && /^[a-z]{2}$/i.test(value) ? value.toUpperCase() : value;
};

/** One draft/save owner for both the performer page and the existing edit dialog. */
export const usePerformerDetailsForm = (
  libraryId: string,
  entityId: string,
  graph: CatalogEntityGraph | undefined
) => {
  const client = useQueryClient();
  const target = `${libraryId}:${entityId}`;
  const [draft, setDraft] = useState<{
    target: string;
    edits: Partial<Record<DetailField, string>>;
  }>({ target, edits: {} });
  useEffect(() => {
    setDraft((current) => (current.target === target ? current : { target, edits: {} }));
  }, [target]);
  const edits = draft.target === target ? draft.edits : {};
  const claims = selectProfileClaims(graph?.metadataClaims ?? []);
  const baseline: Record<DetailField, string> = {
    name: graph?.entity.name ?? '',
    description: graph?.entity.description ?? '',
    ...Object.fromEntries(
      performerDetailFields.map((field) => [
        field,
        claimText(claims.get(field)?.value, field === 'aliases' ? '\n' : ', '),
      ])
    ),
  } as Record<DetailField, string>;
  const values = { ...baseline, ...edits };
  const changed = (field: DetailField) => values[field] !== baseline[field];
  const dirty = Boolean(
    graph && (['name', 'description', ...performerDetailFields] as DetailField[]).some(changed)
  );
  const setValue = (field: DetailField, value: string) =>
    setDraft((current) => ({
      target,
      edits: { ...(current.target === target ? current.edits : {}), [field]: value },
    }));
  const save = useMutation({
    mutationFn: async () => {
      const key = queryKeys.catalogEntity(libraryId, entityId);
      const pending = performerDetailFields.filter(changed).map((field) => ({
        field,
        text: values[field],
        value: serializeDetail(field, values[field]),
      }));
      const general = {
        ...(changed('name') ? { name: values.name.trim() } : {}),
        ...(changed('description') ? { description: values.description } : {}),
      };
      const acknowledge = (field: DetailField, text: string) =>
        setDraft((current) => {
          if (current.target !== target || current.edits[field] !== text) return current;
          const next = { ...current.edits };
          delete next[field];
          return { target, edits: next };
        });
      let failed = false;
      if (Object.keys(general).length) {
        try {
          const updated = await updateCatalogEntity(libraryId, entityId, general);
          client.setQueryData<CatalogEntityGraph>(key, (current) =>
            current ? { ...current, entity: updated } : current
          );
          if ('name' in general) acknowledge('name', values.name);
          if ('description' in general) acknowledge('description', values.description);
        } catch {
          failed = true;
        }
      }
      for (const { field, text, value } of pending) {
        try {
          const saved = await setMetadataOverride(libraryId, entityId, field, value);
          client.setQueryData<CatalogEntityGraph>(key, (current) =>
            current
              ? {
                  ...current,
                  metadataClaims: [
                    ...current.metadataClaims.filter((claim) => claim.field !== field),
                    {
                      id: saved.overrideId ?? '',
                      field,
                      value: saved.value,
                      provider: 'manual',
                      providerVersion: 'manual-v1',
                      evidence: { origin: 'operator' },
                      confidence: 1,
                      authority: 100,
                      observedAt: saved.observedAt,
                      // The server projects an active override as an eligible claim.
                      status: 'eligible',
                      expiredAt: null,
                    },
                  ],
                }
              : current
          );
          acknowledge(field, text);
        } catch {
          failed = true;
        }
      }
      refreshCatalogEntity(client, libraryId, 'performer', entityId);
      if (failed)
        throw new Error(
          t`Some changes could not be saved. Your unsaved edits are kept. Try again.`
        );
    },
  });
  return { values, setValue, dirty, save };
};
