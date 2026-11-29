import React from 'react';
import { t } from '@lingui/core/macro';

/**
 * The alias a search matched an entity by, shown under its name ("AKA Corinne"), so a result found
 * by an alias says why it answers the search. Renders nothing without one.
 */
const AlsoKnownAs: React.FC<{ alias?: string; className?: string }> = ({ alias, className }) =>
  alias ? (
    <span
      className={className ?? 'mt-1 block truncate text-xs text-pearl-400'}
    >{t`AKA ${alias}`}</span>
  ) : null;

export default AlsoKnownAs;
