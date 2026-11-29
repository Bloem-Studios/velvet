import React, { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';
import { XMarkIcon } from '@heroicons/react/24/outline';

import { useFocusTrap } from '../hooks/useFocusTrap';

interface ModalDialogShellProps {
  isOpen: boolean;
  title: string;
  subtitle?: string;
  closeLabel: string;
  closeDisabled?: boolean;
  closeOnBackdropClick?: boolean;
  maxWidthClass?: string;
  children: React.ReactNode;
  onClose: () => void;
}

const ModalDialogShell: React.FC<ModalDialogShellProps> = ({
  isOpen,
  title,
  subtitle,
  closeLabel,
  closeDisabled = false,
  closeOnBackdropClick = false,
  maxWidthClass = 'max-w-2xl',
  children,
  onClose,
}) => {
  // No Escape close while closing is disabled; the trap itself stays active.
  const { containerRef } = useFocusTrap(isOpen, closeDisabled ? undefined : onClose);
  const pointerStartedOnBackdrop = useRef(false);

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

  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-noir-950/90 p-3 sm:p-6"
      onPointerDown={(event) => {
        pointerStartedOnBackdrop.current = event.target === event.currentTarget;
      }}
      onPointerCancel={() => {
        pointerStartedOnBackdrop.current = false;
      }}
      onClick={(event) => {
        const startedOnBackdrop = pointerStartedOnBackdrop.current;
        pointerStartedOnBackdrop.current = false;
        if (
          closeOnBackdropClick &&
          !closeDisabled &&
          startedOnBackdrop &&
          event.target === event.currentTarget
        ) {
          onClose();
        }
      }}
    >
      <div
        ref={containerRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="modal-dialog-heading"
        className={`flex max-h-[min(860px,calc(100dvh-24px))] w-full ${maxWidthClass} flex-col overflow-hidden rounded-lg bg-noir-850 shadow-[0_20px_70px_rgba(0,0,0,0.55)]`}
      >
        <header className="flex shrink-0 items-start justify-between gap-4 border-b border-noir-700 px-4 py-4 sm:px-6">
          <div className="min-w-0">
            <h2 id="modal-dialog-heading" className="text-lg font-semibold text-pearl-50">
              {title}
            </h2>
            {subtitle && <p className="mt-1 truncate text-sm text-pearl-500">{subtitle}</p>}
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={closeDisabled}
            aria-label={closeLabel}
            className="flex min-h-[44px] min-w-[44px] shrink-0 items-center justify-center rounded-md text-pearl-400 transition-colors hover:bg-noir-700 hover:text-pearl-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50"
          >
            <XMarkIcon className="h-5 w-5" aria-hidden="true" />
          </button>
        </header>
        {children}
      </div>
    </div>,
    document.body
  );
};

export default ModalDialogShell;
