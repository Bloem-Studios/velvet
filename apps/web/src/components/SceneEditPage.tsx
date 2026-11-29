import React, { useState } from 'react';
import { t } from '@lingui/core/macro';
import { useBlocker } from '@tanstack/react-router';
import SceneEditDialog, { type SceneEditDialogProps } from './SceneEditDialog';
import ModalDialogShell from './ModalDialogShell';

export default function SceneEditPage(
  props: Omit<SceneEditDialogProps, 'isOpen' | 'presentation'>
) {
  const [dirty, setDirty] = useState(false);
  const blocker = useBlocker({
    shouldBlockFn: () => dirty || props.isSaving,
    enableBeforeUnload: dirty || props.isSaving,
    withResolver: true,
  });
  return (
    <>
      <SceneEditDialog {...props} isOpen presentation="page" onDirtyChange={setDirty} />
      <ModalDialogShell
        isOpen={blocker.status === 'blocked'}
        title={props.isSaving ? t`Saving changes` : t`Discard unsaved changes?`}
        closeLabel={t`Close confirmation`}
        onClose={() => blocker.reset?.()}
      >
        <div className="px-4 py-5 sm:px-6">
          <p className="text-sm text-pearl-300">
            {props.isSaving
              ? t`Wait for saving to finish before leaving this page.`
              : t`Your manual edits have not been saved. Artwork and processing actions already submitted will not be undone.`}
          </p>
          <div className="mt-6 flex flex-wrap justify-end gap-3">
            <button
              type="button"
              autoFocus
              onClick={() => blocker.reset?.()}
              className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 hover:bg-noir-700 focus-visible:ring-2 focus-visible:ring-crimson-400"
            >{t`Keep editing`}</button>
            {!props.isSaving && (
              <button
                type="button"
                onClick={() => blocker.proceed?.()}
                className="min-h-[44px] rounded-md bg-crimson-600 px-4 text-sm text-pearl-50 hover:bg-crimson-500 focus-visible:ring-2 focus-visible:ring-crimson-400"
              >{t`Discard changes`}</button>
            )}
          </div>
        </div>
      </ModalDialogShell>
    </>
  );
}
