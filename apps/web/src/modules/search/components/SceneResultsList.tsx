import SearchResultArtwork from './SearchResultArtwork';
import React from 'react';
import { useNavigate } from '@tanstack/react-router';
import SearchSectionHeader from './SearchSectionHeader';
import { getSearchNavigationIntent, normalizeSearchResult } from '../searchContracts';
import { useSceneNoun } from '../../../bloem/movieNoun';

interface SceneResult {
  id: string;
  title: string;
  date?: string;
  screenshot?: string | null;
  studio_name?: string | null;
  duration?: number | null;
}

interface SceneResultsListProps {
  scenes: SceneResult[];
  selectedIndex: number | null;
  baseIndex: number;
  onMouseEnter: (globalIndex: number) => void;
  onSelect: () => void;
}

function formatDuration(seconds: number | null | undefined): string {
  if (!seconds) return '';
  const mins = Math.floor(seconds / 60);
  const secs = Math.floor(seconds % 60);
  return `${mins}:${secs.toString().padStart(2, '0')}`;
}

const SceneResultsList: React.FC<SceneResultsListProps> = ({
  scenes,
  selectedIndex,
  baseIndex,
  onMouseEnter,
  onSelect,
}) => {
  const navigate = useNavigate();
  const sceneNoun = useSceneNoun(); // Bloem: "Movies" in a movie library

  if (scenes.length === 0) return null;

  return (
    <div>
      <SearchSectionHeader title={sceneNoun.Other} compact />
      {scenes.map((scene, i) => {
        const globalIndex = baseIndex + i;
        const isSelected = selectedIndex === globalIndex;

        return (
          <button
            key={scene.id}
            onClick={() => {
              navigate(
                getSearchNavigationIntent(
                  normalizeSearchResult({ kind: 'scene', id: scene.id, title: scene.title })
                )
              );
              onSelect();
            }}
            onMouseEnter={() => onMouseEnter(globalIndex)}
            data-search-index={globalIndex}
            role="option"
            aria-selected={isSelected}
            className={`w-full flex items-center gap-3 px-3 py-2.5 min-h-[52px] text-start transition-all duration-150 ${
              isSelected ? 'bg-noir-700' : 'hover:bg-noir-700/50'
            }`}
          >
            {/* Thumbnail */}
            <SearchResultArtwork
              id={scene.id}
              kind="scene"
              src={scene.screenshot}
              className="shrink-0 w-16 h-9 object-cover rounded bg-noir-700"
            />
            {/* Info */}
            <div className="flex-1 min-w-0">
              <div className="text-sm text-pearl-100 truncate">
                <bdi>{scene.title}</bdi>
              </div>
              <div className="text-xs text-pearl-500 truncate">
                {scene.studio_name}
                {scene.studio_name && scene.duration ? ' · ' : ''}
                {scene.duration ? formatDuration(scene.duration) : ''}
              </div>
            </div>
          </button>
        );
      })}
    </div>
  );
};

export default SceneResultsList;
