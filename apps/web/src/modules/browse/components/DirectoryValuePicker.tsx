import React, { useState } from 'react';
import { XMarkIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

interface Option {
  value: string;
  label: string;
}

interface Props {
  label: string;
  selected: string[];
  options?: Option[];
  onChange: (values: string[]) => void;
}

/** Keeps a metadata filter as URL-backed values without loading every profile. */
const DirectoryValuePicker: React.FC<Props> = ({ label, selected, options = [], onChange }) => {
  const [input, setInput] = useState('');
  const needle = input.trim().toLocaleLowerCase();
  const choices = options.filter(
    (option) =>
      !selected.some((value) => value.toLocaleLowerCase() === option.value.toLocaleLowerCase()) &&
      (!needle || option.label.toLocaleLowerCase().includes(needle))
  );
  const add = (value: string) => {
    const trimmed = value.trim();
    if (
      trimmed &&
      selected.length < 10 &&
      !selected.some((item) => item.toLocaleLowerCase() === trimmed.toLocaleLowerCase())
    ) {
      onChange([...selected, trimmed]);
    }
    setInput('');
  };

  return (
    <div className="min-w-0 text-xs font-medium text-pearl-400">
      <label>
        {label}
        <input
          type="search"
          value={input}
          onChange={(event) => setInput(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter' && needle) {
              event.preventDefault();
              add(choices[0]?.value ?? input);
            }
          }}
          placeholder={t`Search or add a value`}
          className="mt-1 min-h-11 w-full rounded-md border border-noir-600 bg-noir-900 px-3 text-sm text-pearl-100"
        />
      </label>
      {selected.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {selected.map((value) => (
            <button
              key={value}
              type="button"
              onClick={() => onChange(selected.filter((item) => item !== value))}
              aria-label={t`Remove ${label}: ${value}`}
              className="inline-flex min-h-8 items-center gap-1 rounded border border-noir-600 bg-noir-800 px-2 text-xs text-pearl-200 hover:bg-noir-700"
            >
              {options.find((option) => option.value === value)?.label ?? value}
              <XMarkIcon aria-hidden="true" className="h-3 w-3" />
            </button>
          ))}
        </div>
      )}
      {input.trim() && (
        <div className="mt-1 max-h-40 overflow-y-auto rounded-md border border-noir-700 bg-noir-900 p-1">
          {choices.slice(0, 8).map((option) => (
            <button
              key={option.value}
              type="button"
              onClick={() => add(option.value)}
              className="block min-h-9 w-full rounded px-2 text-start text-sm font-normal text-pearl-100 hover:bg-noir-800"
            >
              {option.label}
            </button>
          ))}
          {choices.length === 0 && (
            <button
              type="button"
              onClick={() => add(input)}
              className="block min-h-9 w-full rounded px-2 text-start text-sm font-normal text-pearl-100 hover:bg-noir-800"
            >
              {t`Use “${input.trim()}”`}
            </button>
          )}
        </div>
      )}
    </div>
  );
};

export default DirectoryValuePicker;
