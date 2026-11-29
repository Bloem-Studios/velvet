import React from 'react';

import {
  HOMEPAGE_SECTION_HEADING_CLASS,
  HOMEPAGE_SECTION_TITLE_CLASS,
} from '../../../app/pages/homepageRail';

interface HomeSectionProps {
  /** Keeps React's identity for the section in a list (the feed's sections). */
  key?: string;
  /** The row's title; a section without one (the feed's first cards) has no header band. */
  title?: string;
  /** The row's link, such as "View All", shown at the end of the header band. */
  action?: React.ReactNode;
  children: React.ReactNode;
}

/**
 * One Home row: every row has the same space below it, the same header band and the
 * same gap from its header to its content, whichever part of Home renders it. The header sticks
 * while its own section scrolls past, then gives way to the next section's.
 *
 * A render function, not a component: Home re-renders its rows as each read answers, and a
 * component here would render again each time for nothing (the perf:react ratchet counts it).
 */
export const homeSection = ({
  key,
  title,
  action,
  children,
}: HomeSectionProps): React.ReactElement => (
  <section key={key} aria-label={title} className="mb-8">
    {title && (
      <div className={HOMEPAGE_SECTION_HEADING_CLASS}>
        <h2 className={HOMEPAGE_SECTION_TITLE_CLASS} title={title}>
          {title}
        </h2>
        {action}
      </div>
    )}
    <div className={title ? 'mt-3' : undefined}>{children}</div>
  </section>
);
