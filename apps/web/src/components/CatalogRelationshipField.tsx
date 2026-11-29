import React, { useEffect, useId, useRef } from 'react';
import { Combobox, ComboboxInput, ComboboxOption, ComboboxOptions } from '@headlessui/react';
import { XMarkIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

import LinkSourceNote from './LinkSourceNote';
import type { SceneLinkSource } from './linkSource';

interface RelationshipOption {
  id: string;
  name: string;
}

interface CatalogRelationshipFieldProps {
  label: string;
  multiple: boolean;
  selectedIds: string[];
  /** Includes existing relationships so they remain named before search finishes. */
  entities: RelationshipOption[];
  results: RelationshipOption[];
  search: string;
  isLoading: boolean;
  isError: boolean;
  disabled: boolean;
  /** Opens the result list on focus. Parent pickers stay closed until the search has text. */
  immediate?: boolean;
  /** Where each current link came from; the server sends it to administrators only. */
  sources?: Record<string, SceneLinkSource | undefined>;
  /** Current links the edit removes. Providers will not add them back to the scene. */
  removed?: RelationshipOption[];
  onSearch: (search: string) => void;
  onChange: (ids: string[]) => void;
  onRetry: () => void;
}

const removedNames = (entities: RelationshipOption[]): string =>
  entities.map((entity) => entity.name).join(', ');

export default function CatalogRelationshipField({
  label,
  multiple,
  selectedIds,
  entities,
  results,
  search,
  isLoading,
  isError,
  disabled,
  immediate = true,
  sources = {},
  removed = [],
  onSearch,
  onChange,
  onRetry,
}: CatalogRelationshipFieldProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  const hintId = useId();
  const names = useRef(new Map<string, RelationshipOption>());
  const available = new Map([
    ...names.current,
    ...entities.map((entity) => [entity.id, entity] as const),
  ]);
  const selected = selectedIds.map((id) => available.get(id) ?? { id, name: id });
  const options = results.filter((entity) => !selectedIds.includes(entity.id));

  useEffect(() => {
    // Retain only selected names, not every catalog search the user has made.
    names.current = new Map(selected.map((entity) => [entity.id, entity]));
  });

  const choose = (values: RelationshipOption[]) => {
    names.current = new Map(values.map((entity) => [entity.id, entity]));
    onChange(values.map((entity) => entity.id));
    onSearch('');
  };

  const removedList = removedNames(removed);

  const contents = () => (
    <div className="relative mt-2">
      <div className="flex min-h-[44px] flex-wrap items-center gap-1 rounded-md border border-noir-600 bg-noir-900 px-2 py-1 focus-within:border-crimson-500 focus-within:ring-1 focus-within:ring-crimson-500">
        {selected.map((entity) => (
          <span
            key={entity.id}
            className="flex max-w-full items-center rounded bg-noir-700 ps-2 text-sm text-pearl-200"
          >
            <span className="min-w-0 break-words">{entity.name}</span>
            <LinkSourceNote source={sources[entity.id]} className="ms-2" />
            <button
              type="button"
              disabled={disabled}
              aria-label={t`Remove ${entity.name}`}
              onClick={() => {
                choose(selected.filter((item) => item.id !== entity.id));
                inputRef.current?.focus();
              }}
              className="flex min-h-[44px] min-w-[44px] shrink-0 items-center justify-center rounded hover:bg-noir-600 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50 sm:min-h-[36px] sm:min-w-[36px]"
            >
              <XMarkIcon className="h-4 w-4" aria-hidden="true" />
            </button>
          </span>
        ))}
        <ComboboxInput
          ref={inputRef}
          aria-label={t`Search ${label}`}
          aria-describedby={!multiple ? hintId : undefined}
          value={search}
          displayValue={() => search}
          onChange={(event) => onSearch(event.target.value)}
          placeholder={t`Search ${label.toLowerCase()}`}
          className="min-h-[36px] min-w-0 basis-36 flex-1 bg-transparent px-1 text-sm text-pearl-100 outline-none placeholder:text-pearl-500 focus-visible:outline-none disabled:opacity-50"
        />
      </div>
      {!multiple && (
        <p
          id={hintId}
          className="mt-1 text-xs text-pearl-500"
        >{t`Choose one studio. Selecting another replaces it.`}</p>
      )}
      {removed.length > 0 && (
        <p role="note" className="mt-1 text-xs text-pearl-400">
          {t`Removing ${removedList}: metadata providers will not add it back to this scene. Adding it back here undoes this.`}
        </p>
      )}
      {!isError && (
        <ComboboxOptions
          modal={false}
          className="absolute inset-x-0 top-full z-20 mt-1 max-h-48 overflow-y-auto rounded-md border border-noir-600 bg-noir-900 p-1 shadow-card focus:outline-none"
        >
          {!isLoading &&
            options.map((entity) => (
              <ComboboxOption
                key={entity.id}
                value={entity}
                className="flex min-h-[44px] cursor-pointer items-center rounded px-3 py-2 text-sm text-pearl-200 data-[focus]:bg-noir-700"
              >
                <span className="break-words">{entity.name}</span>
              </ComboboxOption>
            ))}
          {isLoading && (
            <p role="status" className="px-3 py-3 text-sm text-pearl-500">{t`Loading options…`}</p>
          )}
          {!isLoading && options.length === 0 && (
            <p role="status" className="px-3 py-3 text-sm text-pearl-500">{t`No matches found.`}</p>
          )}
        </ComboboxOptions>
      )}
      {isError && (
        <div>
          <p
            role="alert"
            className="mt-2 text-sm text-crimson-300"
          >{t`Options could not be loaded.`}</p>
          <button
            type="button"
            onClick={onRetry}
            disabled={disabled}
            className="mt-1 min-h-[44px] text-sm text-pearl-300 underline"
          >{t`Try again`}</button>
        </div>
      )}
    </div>
  );

  return multiple ? (
    <Combobox
      multiple
      immediate={immediate}
      by="id"
      value={selected}
      disabled={disabled}
      onChange={choose}
    >
      {contents()}
    </Combobox>
  ) : (
    <Combobox
      immediate={immediate}
      by="id"
      value={selected[0] ?? null}
      disabled={disabled}
      onChange={(entity) => {
        // Headless UI emits null when search text is cleared. Only the explicit
        // remove button should clear an existing relationship.
        if (entity) choose([entity]);
      }}
    >
      {contents()}
    </Combobox>
  );
}
