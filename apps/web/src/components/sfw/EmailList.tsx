// src/components/sfw/EmailList.tsx
import React from 'react';
import {
  ArchiveBoxIcon,
  TrashIcon,
  EnvelopeOpenIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
} from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';
import { getFormattingLocale } from '../../i18n/formattingLocale';
import { useAppLocale } from '../../i18n/LinguiAppProvider';
import { useVirtualizer } from '@tanstack/react-virtual';

const ESTIMATED_EMAIL_ROW_HEIGHT = 56;
const VIRTUAL_EMAIL_ROW_THRESHOLD = 20;

interface EmailListProps {
  children: React.ReactNode; // EmailRow items
  totalCount: number;
  currentPage: number;
  pageSize: number;
  onNextPage?: () => void;
  onPrevPage?: () => void;
  folderLabel: string;
}

const EmailList: React.FC<EmailListProps> = ({
  children,
  totalCount,
  currentPage,
  pageSize,
  onNextPage,
  onPrevPage,
  folderLabel,
}) => {
  const { locale } = useAppLocale();
  const formattedTotal = totalCount.toLocaleString(getFormattingLocale(locale));
  const scrollParentRef = React.useRef<HTMLDivElement>(null);
  const childItems = React.Children.toArray(children);
  const shouldVirtualize = childItems.length > VIRTUAL_EMAIL_ROW_THRESHOLD;
  const rowVirtualizer = useVirtualizer({
    count: childItems.length,
    getScrollElement: () => scrollParentRef.current,
    estimateSize: () => ESTIMATED_EMAIL_ROW_HEIGHT,
    overscan: 8,
  });
  const start = (currentPage - 1) * pageSize + 1;
  const end = Math.min(currentPage * pageSize, totalCount);

  return (
    <div className="flex flex-col h-full">
      {/* Toolbar */}
      <div className="flex items-center justify-between px-4 py-2 border-b border-gray-200 bg-white flex-shrink-0">
        <div className="flex items-center gap-2">
          <input
            type="checkbox"
            className="h-4 w-4 rounded border-gray-300 text-blue-600"
            title={t`Select all`}
            readOnly
          />

          <div className="h-5 w-px bg-gray-300 mx-1" />
          <button
            className="p-1.5 text-gray-500 hover:text-gray-700 hover:bg-gray-100 rounded transition-colors"
            title={t`Archive`}
          >
            <ArchiveBoxIcon className="h-4 w-4" />
          </button>
          <button
            className="p-1.5 text-gray-500 hover:text-gray-700 hover:bg-gray-100 rounded transition-colors"
            title={t`Delete`}
          >
            <TrashIcon className="h-4 w-4" />
          </button>
          <button
            className="p-1.5 text-gray-500 hover:text-gray-700 hover:bg-gray-100 rounded transition-colors"
            title={t`Mark as read`}
          >
            <EnvelopeOpenIcon className="h-4 w-4" />
          </button>
        </div>

        {/* Pagination */}
        <div className="flex items-center gap-2 text-xs text-gray-500">
          <span className="tabular-nums">
            {totalCount > 0 ? t`${start}–${end} of ${formattedTotal}` : t`No messages`}
          </span>
          <button
            onClick={onPrevPage}
            disabled={currentPage <= 1}
            className="p-1 text-gray-500 hover:text-gray-700 disabled:text-gray-300 transition-colors"
          >
            <ChevronLeftIcon className="rtl:-scale-x-100 h-4 w-4" />
          </button>
          <button
            onClick={onNextPage}
            disabled={end >= totalCount}
            className="p-1 text-gray-500 hover:text-gray-700 disabled:text-gray-300 transition-colors"
          >
            <ChevronRightIcon className="rtl:-scale-x-100 h-4 w-4" />
          </button>
        </div>
      </div>

      {/* Folder tab label */}
      <div className="px-4 py-1.5 bg-gray-50 border-b border-gray-200 flex-shrink-0">
        <span className="text-xs font-medium text-gray-600">{folderLabel}</span>
      </div>

      {/* Email rows */}
      <div ref={scrollParentRef} className="flex-1 overflow-y-auto">
        {shouldVirtualize ? (
          <div
            className="relative w-full"
            data-testid="virtual-email-list"
            style={{ height: `${rowVirtualizer.getTotalSize()}px` }}
          >
            {rowVirtualizer.getVirtualItems().map((virtualRow) => {
              const child = childItems[virtualRow.index];
              if (!child) return null;

              return (
                <div
                  key={virtualRow.key}
                  ref={rowVirtualizer.measureElement}
                  className="absolute left-0 top-0 w-full"
                  data-index={virtualRow.index}
                  style={{ transform: `translateY(${virtualRow.start}px)` }}
                >
                  {child}
                </div>
              );
            })}
          </div>
        ) : (
          children
        )}
      </div>
    </div>
  );
};

export default EmailList;
