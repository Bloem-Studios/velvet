import React from 'react';
import { t } from '@lingui/core/macro';

export interface EditorPageActionsProps {
  /** The form's id: Save submits it from the header. */
  formId: string;
  dirty: boolean;
  saving: boolean;
  /** Whether the changes can be saved (for example a required name is filled in). */
  canSave?: boolean;
  onClose: () => void;
  /** Runs before Save submits, for example to show the form's section. */
  onSave?: () => void;
  /** Puts Unsaved changes at the start and the buttons at the end (the unsaved-changes bar). */
  spread?: boolean;
}

/**
 * A full-page editor's actions, top right in its header beside the title: Done
 * when there is nothing to save; Cancel and Save while there are changes. They are ordinary page
 * actions, never a bar stuck over the page. While there are changes and the header is scrolled
 * away, `UnsavedChangesBar` repeats these same actions at the editor's end.
 */
const EditorPageActions: React.FC<EditorPageActionsProps> = ({
  formId,
  dirty,
  saving,
  canSave = true,
  onClose,
  onSave,
  spread = false,
}) => (
  // Cancel and Save wrap together, so a narrow row puts Unsaved changes above both buttons.
  <div
    className={`flex flex-wrap items-center gap-2 sm:gap-3 ${spread ? 'justify-start' : 'justify-end'}`}
  >
    {dirty && <span className="text-sm text-pearl-300">{t`Unsaved changes`}</span>}
    <div className="ms-auto flex items-center gap-2 sm:gap-3">
      <button
        type="button"
        onClick={onClose}
        disabled={saving}
        className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-300 hover:bg-noir-800 focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50"
      >
        {dirty ? t`Cancel` : t`Done`}
      </button>
      {dirty && (
        <button
          type="submit"
          form={formId}
          onClick={onSave}
          disabled={saving || !canSave}
          className="min-h-[44px] rounded-md bg-crimson-600 px-5 text-sm font-medium text-pearl-50 hover:bg-crimson-500 focus-visible:ring-2 focus-visible:ring-crimson-300 disabled:opacity-50"
        >
          {saving ? t`Saving…` : t`Save changes`}
        </button>
      )}
    </div>
  </div>
);

export default EditorPageActions;
