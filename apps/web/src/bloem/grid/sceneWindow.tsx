import { type ReactNode } from 'react';

import type {
  CanonicalSceneListItem,
  CanonicalSceneListOptions,
  CanonicalScenePage,
} from '../../platform/velvet/canonicalScenesSdk';
import { WindowedGrid } from './WindowedGrid';
import { sceneWindowPage } from './sceneWindowPages';

// Bloem: scene lists as windowed grids (pages: sceneWindowPages.ts).

/** A placeholder card for a scene not loaded yet (the shape of the Scenes page's skeleton card). */
export const ScenePlaceholderCard = ({ aspect = 'aspect-video' }: { aspect?: string }) => (
  <div
    aria-hidden="true"
    data-placeholder-card
    className="overflow-hidden rounded-lg border border-noir-700/60 bg-noir-850"
  >
    <div className={`${aspect} animate-pulse bg-noir-800 motion-reduced:animate-none`} />
    <div className="space-y-2 p-3">
      <div className="h-4 w-2/3 rounded bg-noir-800" />
      <div className="h-4 w-1/3 rounded bg-noir-800" />
    </div>
  </div>
);

export interface WindowedSceneGridProps {
  /** Off: the ordinary grid (`fallback`), e.g. while the list is filtered in the browser. */
  enabled?: boolean;
  libraryId: string;
  query?: string;
  options: CanonicalSceneListOptions;
  /** The list's query key (without the snapshot). */
  queryKey: readonly unknown[];
  firstPage: CanonicalScenePage | undefined;
  className: string;
  renderScene: (scene: CanonicalSceneListItem, index: number) => ReactNode;
  placeholder?: ReactNode;
  estimateRowHeight: number;
  fallback: ReactNode;
  label?: string;
}

/** A scene list as a windowed grid once its first page (with a snapshot) is in; until then, `fallback`. */
export function WindowedSceneGrid({
  enabled = true,
  libraryId,
  query,
  options,
  queryKey,
  firstPage,
  className,
  renderScene,
  placeholder,
  estimateRowHeight,
  fallback,
  label,
}: WindowedSceneGridProps) {
  const snapshot = firstPage?.snapshot;
  // listCanonicalScenes reads 100 when the options name no limit.
  const pageSize = firstPage?.items.length ? (options.limit ?? 100) : 0;
  return (
    <WindowedGrid<CanonicalSceneListItem>
      enabled={enabled && Boolean(snapshot) && pageSize > 0}
      fallback={fallback}
      total={firstPage?.total ?? 0}
      pageSize={pageSize || 1}
      firstPage={firstPage?.items ?? []}
      pageQueryKey={[...queryKey, snapshot]}
      fetchPage={(offset, signal) =>
        sceneWindowPage(libraryId, query, options, snapshot ?? '', offset, signal)
      }
      className={className}
      getKey={(scene) => scene.id}
      renderItem={renderScene}
      renderPlaceholder={() => placeholder ?? <ScenePlaceholderCard />}
      estimateRowHeight={estimateRowHeight}
      label={label}
    />
  );
}
