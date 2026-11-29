import React, { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { useQuery } from '@tanstack/react-query';
import { ArrowUpIcon, FolderIcon, ServerStackIcon, XMarkIcon } from '@heroicons/react/24/outline';

import { useFocusTrap } from '../../../hooks/useFocusTrap';
import { sourceDirectoriesQuery } from '../../../platform/admin/librarySourcesQueries';

interface SourceDirectoryPickerProps {
  isOpen: boolean;
  onClose: () => void;
  onSelect: (path: string) => void;
}

const SourceDirectoryPicker: React.FC<SourceDirectoryPickerProps> = ({
  isOpen,
  onClose,
  onSelect,
}) => {
  const [path, setPath] = useState<string | undefined>();
  const { containerRef } = useFocusTrap(isOpen, onClose);
  const directoryQuery = useQuery({ ...sourceDirectoriesQuery(path), enabled: isOpen });

  useEffect(() => {
    if (isOpen) setPath(undefined);
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) return;
    const appRoot = document.getElementById('root') as (HTMLElement & { inert: boolean }) | null;
    const wasInert = appRoot?.inert ?? false;
    const previousOverflow = document.body.style.overflow;
    if (appRoot) appRoot.inert = true;
    document.body.style.overflow = 'hidden';
    return () => {
      if (appRoot) appRoot.inert = wasInert;
      document.body.style.overflow = previousOverflow;
    };
  }, [isOpen]);

  if (!isOpen) return null;
  const currentPath = directoryQuery.data?.path ?? path ?? '';

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-noir-950/90 p-3 sm:p-6">
      <div
        ref={containerRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="source-directory-heading"
        className="flex max-h-[min(720px,calc(100dvh-24px))] w-full max-w-xl flex-col overflow-hidden rounded-lg bg-noir-850 shadow-[0_20px_70px_rgba(0,0,0,0.55)]"
      >
        <header className="flex items-start justify-between gap-4 border-b border-noir-700 px-4 py-4 sm:px-5">
          <div className="min-w-0">
            <h2 id="source-directory-heading" className="text-lg font-semibold text-pearl-50">
              Choose a server folder
            </h2>
            <p className="mt-1 text-sm text-pearl-500">
              Only media folders mounted into Velvet are available.
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close folder browser"
            className="flex min-h-[44px] min-w-[44px] items-center justify-center rounded-md text-pearl-400 hover:bg-noir-700 hover:text-pearl-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
          >
            <XMarkIcon className="h-5 w-5" aria-hidden="true" />
          </button>
        </header>

        <div className="flex min-h-0 flex-1 flex-col p-4 sm:p-5">
          {directoryQuery.data && directoryQuery.data.roots.length > 1 ? (
            <div className="mb-3 flex flex-wrap gap-2" aria-label="Mounted media roots">
              {directoryQuery.data.roots.map((root) => (
                <button
                  key={root}
                  type="button"
                  onClick={() => setPath(root)}
                  aria-pressed={currentPath === root}
                  className="min-h-[36px] rounded-md border border-noir-600 px-3 font-mono text-xs text-pearl-300 hover:bg-noir-800 aria-pressed:border-crimson-600 aria-pressed:text-pearl-50"
                >
                  {root}
                </button>
              ))}
            </div>
          ) : null}
          <div className="flex min-w-0 items-center gap-2">
            {directoryQuery.data?.parentPath ? (
              <button
                type="button"
                onClick={() => setPath(directoryQuery.data?.parentPath ?? undefined)}
                aria-label="Parent folder"
                className="flex min-h-[44px] min-w-[44px] items-center justify-center rounded-md border border-noir-600 text-pearl-300 hover:bg-noir-800"
              >
                <ArrowUpIcon className="h-4 w-4" aria-hidden="true" />
              </button>
            ) : null}
            <div className="min-w-0 flex-1 truncate rounded-md bg-noir-900 px-3 py-2.5 font-mono text-sm text-pearl-300">
              {currentPath || 'Loading…'}
            </div>
          </div>

          <div className="mt-4 min-h-0 flex-1 overflow-y-auto rounded-md border border-noir-700 bg-noir-900">
            {directoryQuery.isPending ? (
              <p role="status" className="p-4 text-sm text-pearl-500">
                Loading folders…
              </p>
            ) : directoryQuery.isError ? (
              <div role="alert" className="p-4 text-sm text-crimson-200">
                <p>This folder could not be opened.</p>
                <button
                  type="button"
                  onClick={() => void directoryQuery.refetch()}
                  className="mt-3 min-h-[44px] rounded-md border border-noir-600 px-3 text-pearl-200 hover:bg-noir-800"
                >
                  Try again
                </button>
              </div>
            ) : directoryQuery.data.items.length > 0 ? (
              <ul className="divide-y divide-noir-700">
                {directoryQuery.data.items.map((directory) => (
                  <li key={directory.path}>
                    <button
                      type="button"
                      onClick={() => setPath(directory.path)}
                      className="flex min-h-[48px] w-full items-center gap-3 px-4 text-start text-sm text-pearl-200 hover:bg-noir-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-crimson-400"
                    >
                      <FolderIcon className="h-5 w-5 shrink-0 text-pearl-500" aria-hidden="true" />
                      <span className="truncate">{directory.name}</span>
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <div className="flex min-h-32 flex-col items-center justify-center p-5 text-center">
                <ServerStackIcon className="h-6 w-6 text-pearl-600" aria-hidden="true" />
                <p className="mt-3 text-sm text-pearl-400">No folders inside this location.</p>
              </div>
            )}
          </div>
          {directoryQuery.data?.truncated ? (
            <p className="mt-2 text-xs text-pearl-500">
              This folder has more entries than can be shown. Choose a narrower mounted folder.
            </p>
          ) : null}
        </div>

        <footer className="flex flex-col-reverse gap-2 border-t border-noir-700 px-4 py-4 sm:flex-row sm:justify-end sm:px-5">
          <button
            type="button"
            onClick={onClose}
            className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-300 hover:bg-noir-800"
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={!currentPath || directoryQuery.isPending || directoryQuery.isError}
            onClick={() => {
              onSelect(currentPath);
              onClose();
            }}
            className="min-h-[44px] rounded-md bg-crimson-600 px-4 text-sm font-medium text-pearl-50 hover:bg-crimson-500 disabled:cursor-not-allowed disabled:opacity-45"
          >
            Use this folder
          </button>
        </footer>
      </div>
    </div>,
    document.body
  );
};

export default SourceDirectoryPicker;
